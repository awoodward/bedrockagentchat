# Bedrock Agent Chat App (Go)

A simple real-time chat application written in Go that integrates with **AWS Bedrock Agents**. It features a web interface that streams responses from the Bedrock Agent and maintains an in-memory chat session.

## Features

- Sends user messages to AWS Bedrock Agents
- Real-time streamed responses via event stream
- Simple HTML UI with message history
- Easy setup using environment variables

## Requirements

- Go 1.20+
- AWS account with access to Bedrock Agents
- Valid Bedrock Agent ID and optional Alias ID
- `.env` file with AWS and agent configuration

## Installation

### 1. Clone the repository

```bash
git clone https://github.com/awoodward/bedrockagentchat.git
cd bedrockagentchat
