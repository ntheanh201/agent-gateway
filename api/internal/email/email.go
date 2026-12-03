// Package email implements the SES/Resend output action providers.
package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	sestypes "github.com/aws/aws-sdk-go-v2/service/sesv2/types"

	"mcp-relay/api/internal/config"
)

// Params is an email output request.
type Params struct {
	To       string
	Subject  string
	Body     string
	RunID    string
	TaskName string
}

// Result reports delivery outcome.
type Result struct {
	Success   bool
	MessageID string
	Error     string
}

// Service sends task output email.
type Service struct {
	cfg *config.Config
	log *slog.Logger
}

// New builds an email service.
func New(cfg *config.Config, log *slog.Logger) *Service { return &Service{cfg: cfg, log: log} }

// ValidateConfiguration logs the same startup diagnostics as the Node implementation.
func (s *Service) ValidateConfiguration() {
	hasSES := s.cfg.AWSRegion != "" && s.cfg.AWSSESFrom != ""
	hasResend := s.cfg.ResendAPIKey != "" && s.cfg.ResendFrom != ""
	if hasSES {
		s.log.Info("email provider configured (AWS SES)", "region", s.cfg.AWSRegion, "from", s.cfg.AWSSESFrom)
	} else if hasResend {
		s.log.Info("email provider configured (Resend)", "from", s.cfg.ResendFrom)
	} else {
		s.log.Warn("no email provider configured; email output actions will not work")
	}
}

var tagRe = regexp.MustCompile(`(?i)</?[a-z][a-z0-9]*(\s[^>]*)?>`)

// formatContent mirrors formatEmailContent: HTML bodies keep their markup and
// get an origin paragraph prepended; plain text gets an origin line.
func formatContent(body, taskName string) (html, text string) {
	origin := "Sent via MCP Relay task: " + taskName
	if tagRe.MatchString(body) {
		lower := strings.ToLower(body)
		paragraph := "<p>" + origin + "</p>"
		if i := strings.Index(lower, "<body"); i >= 0 {
			if j := strings.Index(lower[i:], ">"); j >= 0 {
				pos := i + j + 1
				return body[:pos] + paragraph + body[pos:], ""
			}
		}
		return paragraph + body, ""
	}
	return "", origin + "\n\n" + strings.TrimSpace(body)
}

// Send delivers via SES when configured, otherwise Resend.
func (s *Service) Send(ctx context.Context, p Params) Result {
	html, text := formatContent(p.Body, p.TaskName)
	if s.cfg.AWSRegion != "" && s.cfg.AWSSESFrom != "" {
		return s.sendSES(ctx, p, html, text)
	}
	if s.cfg.ResendAPIKey != "" && s.cfg.ResendFrom != "" {
		return s.sendResend(ctx, p, html, text)
	}
	return Result{Success: false, Error: "No email provider configured. Please set either AWS SES or Resend environment variables."}
}

func (s *Service) sendSES(ctx context.Context, p Params, html, text string) Result {
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(s.cfg.AWSRegion)}
	if s.cfg.AWSAccessKeyID != "" && s.cfg.AWSSecretAccessKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			s.cfg.AWSAccessKeyID, s.cfg.AWSSecretAccessKey, "",
		)))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return Result{Success: false, Error: err.Error()}
	}
	client := sesv2.NewFromConfig(awsCfg)
	content := &sestypes.EmailContent{
		Simple: &sestypes.Message{
			Subject: &sestypes.Content{Data: aws.String(p.Subject), Charset: aws.String("UTF-8")},
			Body: &sestypes.Body{
				Html: func() *sestypes.Content {
					if html == "" {
						return nil
					}
					return &sestypes.Content{Data: aws.String(html), Charset: aws.String("UTF-8")}
				}(),
				Text: func() *sestypes.Content {
					if text == "" {
						return nil
					}
					return &sestypes.Content{Data: aws.String(text), Charset: aws.String("UTF-8")}
				}(),
			},
		},
	}
	in := &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(s.cfg.AWSSESFrom),
		Destination:      &sestypes.Destination{ToAddresses: []string{p.To}},
		Content:          content,
	}
	if s.cfg.AWSSESConfigurationSet != "" {
		in.ConfigurationSetName = aws.String(s.cfg.AWSSESConfigurationSet)
	}
	out, err := client.SendEmail(ctx, in)
	if err != nil {
		return Result{Success: false, Error: err.Error()}
	}
	return Result{Success: true, MessageID: aws.ToString(out.MessageId)}
}

func (s *Service) sendResend(ctx context.Context, p Params, html, text string) Result {
	payload := map[string]any{
		"from":    s.cfg.ResendFrom,
		"to":      []string{p.To},
		"subject": p.Subject,
	}
	if html != "" {
		payload["html"] = html
	} else {
		payload["text"] = text
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(body))
	if err != nil {
		return Result{Success: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.ResendAPIKey)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Result{Success: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	var parsed struct {
		ID    string `json:"id"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Error != nil {
		msg := fmt.Sprintf("resend request failed (HTTP %d)", resp.StatusCode)
		if parsed.Error != nil {
			msg = parsed.Error.Message
		}
		return Result{Success: false, Error: msg}
	}
	return Result{Success: true, MessageID: parsed.ID}
}
