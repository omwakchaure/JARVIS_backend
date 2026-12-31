package mailer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Gmail sends one message at a time through the Gmail API. Other providers can
// implement Sender without changing the draft queue or HTTP handlers.
type Gmail struct {
	ClientID     string
	ClientSecret string
	RefreshToken string
	User         string
	HTTPClient   *http.Client
}

func NewGmail(clientID, clientSecret, refreshToken, user string) *Gmail {
	return &Gmail{
		ClientID: clientID, ClientSecret: clientSecret, RefreshToken: refreshToken, User: user,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (g *Gmail) Name() string { return "Gmail" }

func (g *Gmail) Configured() bool {
	return g != nil && strings.TrimSpace(g.ClientID) != "" && strings.TrimSpace(g.ClientSecret) != "" &&
		strings.TrimSpace(g.RefreshToken) != "" && strings.TrimSpace(g.User) != ""
}

func (g *Gmail) Send(ctx context.Context, message Message) error {
	if !g.Configured() {
		return fmt.Errorf("mail sender is not configured")
	}
	if strings.TrimSpace(message.From) == "" {
		message.From = g.User
	}
	form := url.Values{
		"client_id":     {g.ClientID},
		"client_secret": {g.ClientSecret},
		"refresh_token": {g.RefreshToken},
		"grant_type":    {"refresh_token"},
	}
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := g.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return fmt.Errorf("provider token request failed: %w", err)
	}
	defer tokenResp.Body.Close()
	tokenData, _ := io.ReadAll(io.LimitReader(tokenResp.Body, 1<<20))
	if tokenResp.StatusCode < 200 || tokenResp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(tokenData, &failure)
		return fmt.Errorf("provider authorization failed (HTTP %d, %s)", tokenResp.StatusCode, failure.Error)
	}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(tokenData, &token); err != nil || token.AccessToken == "" {
		return fmt.Errorf("provider token response did not include an access token")
	}

	rawMessage, err := buildGmailMIME(message)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{"raw": base64.RawURLEncoding.EncodeToString(rawMessage)})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token.AccessToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("provider send request failed: %w", err)
	}
	defer response.Body.Close()
	responseData, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(responseData, &failure)
		return fmt.Errorf("provider rejected the message (HTTP %d): %s", response.StatusCode, failure.Error.Message)
	}
	return nil
}

func buildGmailMIME(message Message) ([]byte, error) {
	var raw bytes.Buffer
	fmt.Fprintf(&raw, "From: %s\r\nTo: %s\r\nReply-To: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\n",
		message.From, message.To, message.From, mime.QEncoding.Encode("UTF-8", message.Subject))
	writer := multipart.NewWriter(&raw)
	fmt.Fprintf(&raw, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", writer.Boundary())
	textHeader := textproto.MIMEHeader{}
	textHeader.Set("Content-Type", "text/plain; charset=UTF-8")
	textHeader.Set("Content-Transfer-Encoding", "8bit")
	part, err := writer.CreatePart(textHeader)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(part, message.Body); err != nil {
		return nil, err
	}
	if len(message.Attachment) > 0 {
		filename := strings.ReplaceAll(strings.ReplaceAll(filepath.Base(message.FileName), "\r", ""), "\n", "")
		if filename == "" || filename == "." {
			filename = "resume.pdf"
		}
		contentType := message.ContentType
		if _, _, err := mime.ParseMediaType(contentType); err != nil {
			contentType = "application/octet-stream"
		}
		attachmentHeader := textproto.MIMEHeader{}
		attachmentHeader.Set("Content-Type", contentType)
		attachmentHeader.Set("Content-Transfer-Encoding", "base64")
		attachmentHeader.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
		part, err = writer.CreatePart(attachmentHeader)
		if err != nil {
			return nil, err
		}
		encoder := base64.NewEncoder(base64.StdEncoding, part)
		if _, err := encoder.Write(message.Attachment); err != nil {
			return nil, err
		}
		if err := encoder.Close(); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return raw.Bytes(), nil
}
