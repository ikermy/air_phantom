package cloud

import (
	"testing"

	airv1 "github.com/ikermy/air-common/v2/gen/go/air/v1"
)

func TestIsCommandFrame(t *testing.T) {
	if !isCommandFrame(&airv1.RelayFrame{Type: "command", Payload: []byte(`{"command":"shutdown"}`)}) {
		t.Fatal("command frame not detected")
	}
	if isCommandFrame(&airv1.RelayFrame{Type: "answer_delta", Payload: []byte(`{"type":"answer_delta"}`)}) {
		t.Fatal("answer frame detected as command")
	}
	if isCommandFrame(nil) {
		t.Fatal("nil frame detected as command")
	}
}
