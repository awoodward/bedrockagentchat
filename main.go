package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime/types"
	"github.com/joho/godotenv"
)

// Message represents a chat message
type Message struct {
	Content   string
	IsUser    bool
	Timestamp time.Time
}

// ChatSession represents a chat session with messages
type ChatSession struct {
	SessionID    string
	Messages     []Message
	BedrockID    string // Bedrock agent session ID
	LastActivity time.Time
	mu           sync.RWMutex
}

// SessionManager manages all chat sessions
type SessionManager struct {
	sessions map[string]*ChatSession
	mu       sync.RWMutex
}

// PageData holds the data for template rendering
type PageData struct {
	Messages []Message
}

var (
	sessionManager *SessionManager
	tmpl           *template.Template
	bedrockAgent   *bedrockagentruntime.Client
)

func init() {
	// Load environment variables from .env file
	err := godotenv.Load()
	if err != nil {
		log.Printf("Warning: Error loading .env file: %v", err)
		log.Println("Continuing with system environment variables...")
	}

	// Parse the HTML template
	tmpl, err = template.ParseFiles("templates/chat.html")
	if err != nil {
		log.Fatal("Error parsing template:", err)
	}

	// Initialize session manager
	sessionManager = &SessionManager{
		sessions: make(map[string]*ChatSession),
	}

	// Initialize AWS Bedrock Agent client
	initializeBedrockClient()

	// Start session cleanup routine
	go sessionCleanupRoutine()
}

func initializeBedrockClient() {
	awsRegion := os.Getenv("AWS_REGION")
	if awsRegion == "" {
		awsRegion = "us-east-1" // Default region
		log.Printf("AWS_REGION not set, using default: %s", awsRegion)
	}

	awsAccessKeyID := os.Getenv("AWS_ACCESS_KEY_ID")
	awsSecretAccessKey := os.Getenv("AWS_SECRET_ACCESS_KEY")

	if awsAccessKeyID == "" || awsSecretAccessKey == "" {
		log.Fatal("AWS credentials not found. Please set AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY in .env file")
	}

	// Check if Agent ID is provided
	agentID := os.Getenv("BEDROCK_AGENT_ID")
	if agentID == "" {
		log.Fatal("BEDROCK_AGENT_ID not found. Please set BEDROCK_AGENT_ID in .env file")
	}

	cfg, err := config.LoadDefaultConfig(context.TODO(),
		config.WithRegion(awsRegion),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			awsAccessKeyID,
			awsSecretAccessKey,
			"", // session token (optional)
		)),
	)
	if err != nil {
		log.Fatal("Error loading AWS config:", err)
	}

	bedrockAgent = bedrockagentruntime.NewFromConfig(cfg)

	log.Printf("AWS Bedrock Agent client initialized for region: %s", awsRegion)
	log.Printf("Using Agent ID: %s", agentID)
}

// generateSessionID creates a random session ID
func generateSessionID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		// Fallback to timestamp-based ID if random generation fails
		return fmt.Sprintf("session-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(bytes)
}

// NewSession creates a new chat session
func (sm *SessionManager) NewSession() *ChatSession {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sessionID := generateSessionID()
	bedrockSessionID := fmt.Sprintf("bedrock-session-%d-%s", time.Now().Unix(), sessionID[:8])

	session := &ChatSession{
		SessionID:    sessionID,
		Messages:     make([]Message, 0),
		BedrockID:    bedrockSessionID,
		LastActivity: time.Now(),
	}

	sm.sessions[sessionID] = session
	log.Printf("Created new session: %s (Bedrock ID: %s)", sessionID, bedrockSessionID)

	return session
}

// GetSession retrieves a session by ID
func (sm *SessionManager) GetSession(sessionID string) (*ChatSession, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	session, exists := sm.sessions[sessionID]
	if exists {
		session.LastActivity = time.Now()
	}
	return session, exists
}

// GetOrCreateSession gets an existing session or creates a new one
func (sm *SessionManager) GetOrCreateSession(sessionID string) *ChatSession {
	if sessionID != "" {
		if session, exists := sm.GetSession(sessionID); exists {
			return session
		}
	}
	return sm.NewSession()
}

// RemoveSession removes a session from the manager
func (sm *SessionManager) RemoveSession(sessionID string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	delete(sm.sessions, sessionID)
	log.Printf("Removed session: %s", sessionID)
}

// AddMessage adds a message to the session
func (s *ChatSession) AddMessage(content string, isUser bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.Messages = append(s.Messages, Message{
		Content:   content,
		IsUser:    isUser,
		Timestamp: time.Now(),
	})
	s.LastActivity = time.Now()
}

// GetMessages returns a copy of messages for safe reading
func (s *ChatSession) GetMessages() []Message {
	s.mu.RLock()
	defer s.mu.RUnlock()

	messages := make([]Message, len(s.Messages))
	copy(messages, s.Messages)
	return messages
}

// sessionCleanupRoutine removes inactive sessions every hour
func sessionCleanupRoutine() {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			cleanupInactiveSessions()
		}
	}
}

// cleanupInactiveSessions removes sessions inactive for more than 24 hours
func cleanupInactiveSessions() {
	sessionManager.mu.Lock()
	defer sessionManager.mu.Unlock()

	cutoff := time.Now().Add(-24 * time.Hour)
	removedCount := 0

	for sessionID, session := range sessionManager.sessions {
		if session.LastActivity.Before(cutoff) {
			delete(sessionManager.sessions, sessionID)
			removedCount++
		}
	}

	if removedCount > 0 {
		log.Printf("Cleaned up %d inactive sessions", removedCount)
	}
}

// getSessionFromRequest extracts session ID from cookie or creates new session
func getSessionFromRequest(w http.ResponseWriter, r *http.Request) *ChatSession {
	var sessionID string

	// Try to get session ID from cookie
	if cookie, err := r.Cookie("session_id"); err == nil {
		sessionID = cookie.Value
	}

	// Get or create session
	session := sessionManager.GetOrCreateSession(sessionID)

	// Set cookie if it's a new session or doesn't exist
	if sessionID != session.SessionID {
		http.SetCookie(w, &http.Cookie{
			Name:     "session_id",
			Value:    session.SessionID,
			Path:     "/",
			MaxAge:   86400 * 7, // 7 days
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
	}

	return session
}

// callBedrockAgent sends a message to AWS Bedrock Agent and returns the response
func callBedrockAgent(userMessage string, bedrockSessionID string) (string, error) {
	// Get agent configuration from environment variables
	agentID := os.Getenv("BEDROCK_AGENT_ID")
	agentAliasID := os.Getenv("BEDROCK_AGENT_ALIAS_ID")
	if agentAliasID == "" {
		agentAliasID = "TSTALIASID" // Default test alias
	}

	// Prepare the invoke agent input
	input := &bedrockagentruntime.InvokeAgentInput{
		AgentId:      aws.String(agentID),
		AgentAliasId: aws.String(agentAliasID),
		SessionId:    aws.String(bedrockSessionID),
		InputText:    aws.String(userMessage),
	}

	// Call the Bedrock Agent
	result, err := bedrockAgent.InvokeAgent(context.TODO(), input)
	if err != nil {
		return "", fmt.Errorf("error calling Bedrock Agent: %w", err)
	}

	// Process the response stream
	var response strings.Builder

	// Get the event stream from the result
	eventStream := result.GetStream()
	defer eventStream.Close()

	// Process each event in the stream
	for event := range result.GetStream().Events() {
		switch e := event.(type) {
		case *types.ResponseStreamMemberChunk:
			// Handle chunk events (contains the actual response text)
			if e.Value.Bytes != nil {
				response.Write(e.Value.Bytes)
			}
		case *types.ResponseStreamMemberTrace:
			// Handle trace events (optional - for debugging)
			log.Printf("Agent trace: %+v", e.Value)
		case *types.ResponseStreamMemberReturnControl:
			// Handle return control events
			log.Printf("Agent return control: %+v", e.Value)
		case *types.ResponseStreamMemberFiles:
			// Handle file events
			log.Printf("Agent files: %+v", e.Value)
		default:
			log.Printf("Unknown event type: %T", e)
		}
	}

	// Check for stream errors
	if err := eventStream.Err(); err != nil {
		return "", fmt.Errorf("error reading event stream: %w", err)
	}

	responseText := response.String()
	if responseText == "" {
		return "I'm sorry, I didn't receive a response from the agent.", nil
	}

	return responseText, nil
}

// chatHandler handles the main chat page
func chatHandler(w http.ResponseWriter, r *http.Request) {
	session := getSessionFromRequest(w, r)

	data := PageData{
		Messages: session.GetMessages(),
	}

	err := tmpl.Execute(w, data)
	if err != nil {
		http.Error(w, "Error rendering template", http.StatusInternalServerError)
		log.Printf("Template error: %v", err)
	}
}

// sendHandler handles sending messages
func sendHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Get the user's session
	session := getSessionFromRequest(w, r)

	// Get the user's message
	userMessage := strings.TrimSpace(r.FormValue("message"))
	if userMessage == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Add user message to session
	session.AddMessage(userMessage, true)

	// Call Bedrock Agent to get AI response
	botResponse, err := callBedrockAgent(userMessage, session.BedrockID)
	if err != nil {
		log.Printf("Error calling Bedrock Agent: %v", err)
		botResponse = "I'm sorry, I encountered an error processing your message. Please try again."
	}

	// Add bot response to session
	session.AddMessage(botResponse, false)

	// Redirect back to chat page
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// clearSessionHandler clears the current session
func clearSessionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Get session ID from cookie
	if cookie, err := r.Cookie("session_id"); err == nil {
		sessionManager.RemoveSession(cookie.Value)
	}

	// Clear the cookie
	http.SetCookie(w, &http.Cookie{
		Name:     "session_id",
		Value:    "",
		Path:     "/",
		MaxAge:   -1, // Expire immediately
		HttpOnly: true,
	})

	// Redirect to home page
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// statusHandler provides basic status information
func statusHandler(w http.ResponseWriter, r *http.Request) {
	sessionManager.mu.RLock()
	sessionCount := len(sessionManager.sessions)
	sessionManager.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"status":"ok","active_sessions":%d}`, sessionCount)
}

func main() {
	// Set up routes
	http.HandleFunc("/", chatHandler)
	http.HandleFunc("/send", sendHandler)
	http.HandleFunc("/clear", clearSessionHandler)
	http.HandleFunc("/status", statusHandler)

	// Get port from environment variable or use default
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	port = ":" + port

	// Start the server
	fmt.Printf("Starting server on http://localhost%s\n", port)
	fmt.Println("Available endpoints:")
	fmt.Println("  GET  / - Chat interface")
	fmt.Println("  POST /send - Send message")
	fmt.Println("  POST /clear - Clear session")
	fmt.Println("  GET  /status - Server status")

	log.Fatal(http.ListenAndServe(port, nil))
}
