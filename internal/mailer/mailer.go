package mailer

import "context"

// Message is a single recipient email with an optional file attachment.
type Message struct {
	From        string
	To          string
	Subject     string
	Body        string
	FileName    string
	ContentType string
	Attachment  []byte
}

// Sender keeps delivery providers interchangeable at the application boundary.
type Sender interface {
	Name() string
	Configured() bool
	Send(context.Context, Message) error
}
