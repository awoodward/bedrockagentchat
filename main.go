package main

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strings"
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

// PageData holds the data for template rendering
type PageData struct {
	Messages []Message
}

// ChatSession represents a chat session with the agent
type ChatSession struct {
	SessionID string
	Messages  []Message
}

// AgentResponse represents the response from Bedrock Agent
type AgentResponse struct {
	Completion string
	Trace      map[string]interface{}
}

var (
	messages     []Message
	tmpl         *template.Template
	bedrockAgent *bedrockagentruntime.Client
	sessionID    string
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

	// Initialize AWS Bedrock Agent client with environment variables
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

	// Generate a session ID for this chat session
	sessionID = fmt.Sprintf("chat-session-%d", time.Now().Unix())

	log.Printf("AWS Bedrock Agent client initialized for region: %s", awsRegion)
	log.Printf("Using Agent ID: %s", agentID)
	log.Printf("Session ID: %s", sessionID)
}

// callBedrockAgent sends a message to AWS Bedrock Agent and returns the response
func callBedrockAgent(userMessage string) (string, error) {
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
		SessionId:    aws.String(sessionID),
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
				// Directly convert bytes to string - no JSON unmarshaling needed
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
	data := PageData{
		Messages: messages,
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

	// Get the user's message
	userMessage := strings.TrimSpace(r.FormValue("message"))
	if userMessage == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// Add user message to chat history
	messages = append(messages, Message{
		Content:   userMessage,
		IsUser:    true,
		Timestamp: time.Now(),
	})

	// Call Bedrock Agent to get AI response
	botResponse, err := callBedrockAgent(userMessage)
	if err != nil {
		log.Printf("Error calling Bedrock Agent: %v", err)
		botResponse = "I'm sorry, I encountered an error processing your message. Please try again."
	}

	// Add bot response to chat history
	messages = append(messages, Message{
		Content:   botResponse,
		IsUser:    false,
		Timestamp: time.Now(),
	})

	// Redirect back to chat page
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func main() {
	// Set up routes
	http.HandleFunc("/", chatHandler)
	http.HandleFunc("/send", sendHandler)

	// Get port from environment variable or use default
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	port = ":" + port

	// Start the server
	fmt.Printf("Starting server on http://localhost%s\n", port)
	log.Fatal(http.ListenAndServe(port, nil))
}
