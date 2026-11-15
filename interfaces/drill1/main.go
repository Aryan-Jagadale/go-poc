package main

import (
	"fmt"
)

// --- Domain types ---

// Notifier sends a notification to a recipient.
type Notifier interface {
	Notify(recipient, message string) error
}

type AttachmentNotifier interface {
	NotifyWithAttachment(recipient, message string, file []byte) error
}

// Email delivers notifications via email.
type Email struct {
	From    string
	SendLog []string // records each send for testability
}

// TODO: implement Notify for Email.
// You choose the receiver type (value or pointer). Think about whether
// Email needs mutation (hint: SendLog).
func (e *Email) Notify(recipient, message string) error {
	e.SendLog = append(e.SendLog, fmt.Sprintf("Email sent to %s: %s", recipient, message))
	return nil
}

func (e *Email) NotifyWithAttachment(recipient, message string, file []byte) error {
	e.SendLog = append(e.SendLog, fmt.Sprintf("NotifyWithAttachment Email sent to %s: %s", recipient, message))
	return nil
}

// SMS delivers notifications via text message.
type SMS struct {
	Provider string
	SendLog  []string
}

// TODO: implement Notify for SMS.
// Same question: value or pointer receiver?
func (s *SMS) Notify(provider, message string) error {
	s.SendLog = append(s.SendLog, fmt.Sprintf("SMS sent to %s: %s", provider, message))
	return nil
}

// Push delivers notifications via push to a device token.
type Push struct {
	AppID   string
	SendLog []string
}

// TODO: implement Notify for Push.
func (p *Push) Notify(appId, message string) error {
	p.SendLog = append(p.SendLog, fmt.Sprintf("Push sent to %s: %s", appId, message))
	return nil
}

// --- Compile-time interface checks ---
// Uncomment the correct lines once you've decided on receivers.
// These should compile. If they don't, that IS the lesson.
//
// var _ Notifier = Email{}
// var _ Notifier = (*Email)(nil)
// var _ Notifier = SMS{}
// var _ Notifier = (*SMS)(nil)
// var _ Notifier = Push{}
// var _ Notifier = (*Push)(nil)

// Broadcast sends a message to a recipient through every Notifier.
// file is optional; if provided, attachment-capable notifiers will receive it.
func Broadcast(notifiers []Notifier, recipient, message string, file ...[]byte) error {
	// Send through each notifier. Return the first error, if any.
	var attachment []byte
	if len(file) > 0 {
		attachment = file[0]
	}

	for _, notify := range notifiers {
		var err error
		if an, ok := notify.(AttachmentNotifier); ok && attachment != nil {
			err = an.NotifyWithAttachment(recipient, message, attachment)
		} else {
			err = notify.Notify(recipient, message)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func main() {
	fmt.Println("Drill 1: Implicit satisfaction + receivers")
}
