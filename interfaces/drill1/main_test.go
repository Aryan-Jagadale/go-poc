package main

import (
	"errors"
	"reflect"
	"testing"
)

// --- Compile-time checks (these must compile) ---
var _ Notifier = (*Email)(nil)
var _ Notifier = (*SMS)(nil)
var _ Notifier = (*Push)(nil)

// --- Method-set reflection tests ---
// These verify that the VALUE type does NOT satisfy Notifier
// when a pointer receiver is used. If you used a value receiver
// instead, this test will fail — that's the point.

func TestEmailValueDoesNotSatisfyNotifier(t *testing.T) {
	notifierType := reflect.TypeOf((*Notifier)(nil)).Elem()
	emailVal := reflect.TypeOf(Email{})
	if emailVal.Implements(notifierType) {
		t.Error("Email (value) should NOT satisfy Notifier when Notify uses a pointer receiver")
	}
}

func TestSMSValueDoesNotSatisfyNotifier(t *testing.T) {
	notifierType := reflect.TypeOf((*Notifier)(nil)).Elem()
	smsVal := reflect.TypeOf(SMS{})
	if smsVal.Implements(notifierType) {
		t.Error("SMS (value) should NOT satisfy Notifier when Notify uses a pointer receiver")
	}
}

func TestPushValueDoesNotSatisfyNotifier(t *testing.T) {
	notifierType := reflect.TypeOf((*Notifier)(nil)).Elem()
	pushVal := reflect.TypeOf(Push{})
	if pushVal.Implements(notifierType) {
		t.Error("Push (value) should NOT satisfy Notifier when Notify uses a pointer receiver")
	}
}

// --- Behaviour tests ---

func TestEmailNotify(t *testing.T) {
	e := &Email{From: "noreply@shop.com"}
	err := e.Notify("alice@example.com", "Your order shipped")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(e.SendLog) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(e.SendLog))
	}
}

func TestSMSNotify(t *testing.T) {
	s := &SMS{Provider: "twilio"}
	err := s.Notify("+1234567890", "Your OTP is 4821")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(s.SendLog) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(s.SendLog))
	}
}

func TestPushNotify(t *testing.T) {
	p := &Push{AppID: "com.shop.app"}
	err := p.Notify("device-token-xyz", "Flash sale!")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(p.SendLog) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(p.SendLog))
	}
}

func TestBroadcast(t *testing.T) {
	e := &Email{From: "noreply@shop.com"}
	s := &SMS{Provider: "twilio"}
	p := &Push{AppID: "com.shop.app"}

	notifiers := []Notifier{e, s, p}
	err := Broadcast(notifiers, "user-42", "Welcome!")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(e.SendLog) != 1 || len(s.SendLog) != 1 || len(p.SendLog) != 1 {
		t.Error("expected each notifier to have 1 log entry after Broadcast")
	}
}

func TestBroadcastStopsOnError(t *testing.T) {
	e := &Email{From: "noreply@shop.com"}
	f := &failNotifier{err: errors.New("gateway timeout")}
	p := &Push{AppID: "com.shop.app"}

	notifiers := []Notifier{e, f, p}
	err := Broadcast(notifiers, "user-42", "Hello")
	if err == nil {
		t.Fatal("expected Broadcast to return the failNotifier's error")
	}
	if len(e.SendLog) != 1 {
		t.Error("Email should have been called before the failure")
	}
	if len(p.SendLog) != 0 {
		t.Error("Push should NOT have been called after the failure")
	}
}

// --- helper: a Notifier that always fails ---

type failNotifier struct {
	err error
}

func (f *failNotifier) Notify(_, _ string) error {
	return f.err
}
