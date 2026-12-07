// Package control is the one external control intent v1 allows (§3.4): a
// same-user file mailbox through which another process asks a session's owner
// to stop. The owner stops itself; nothing here kills a PID.
//
//	run/control/<sessionID>/<requestID>.request.json   written by the asker
//	run/control/<sessionID>/<requestID>.ack.json       written by the owner
//
// Both are written atomically. The asker waits for the ack until its deadline
// and then for the session's record to go; a deadline that passes without an
// ack is an unknown outcome, not a failure to report as success or as refusal.
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"noctis/internal/runtimefs"
	"noctis/internal/uuid"
)

// Limits (§3.4).
const (
	MaxRequestSize int64 = 8 << 10
	// DefaultDeadline is how long an asker waits for the owner to answer.
	DefaultDeadline = 30 * time.Second
	// PollInterval is how often either side looks at the mailbox.
	PollInterval = 250 * time.Millisecond
)

// Request is what an asker writes.
type Request struct {
	RequestID string `json:"requestID"`
	SessionID string `json:"sessionID"`
	// Type is the intent; "stop" is the only one.
	Type string `json:"type"`
	// From is the asking process, for the owner's log and the ack.
	From int `json:"fromPid"`
	// Deadline is a unix second past which the owner ignores the request.
	Deadline int64 `json:"deadline"`
	At       int64 `json:"at"`
}

// Outcomes of a request.
const (
	Accepted = "accepted"
	Rejected = "rejected"
)

// Ack is what the owner writes back.
type Ack struct {
	RequestID string `json:"requestID"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	OwnerPID  int    `json:"ownerPid"`
	At        int64  `json:"at"`
}

// Mailbox is one session's control directory.
type Mailbox struct {
	dir       string
	sessionID string
}

// Open names a session's mailbox under a runtime root.
func Open(runDir, sessionID string) *Mailbox {
	return &Mailbox{dir: filepath.Join(runDir, "control", sessionID), sessionID: sessionID}
}

// Dir is the mailbox directory.
func (m *Mailbox) Dir() string { return m.dir }

// Remove deletes the mailbox. The owner does this on the way out.
func (m *Mailbox) Remove() error { return os.RemoveAll(m.dir) }

// Now is the clock, a seam.
var Now = time.Now

// --- the asking side ------------------------------------------------------------

// Errors an asker tells apart.
var (
	// ErrOutcomeUnknown: the deadline passed without an ack. The owner may
	// still act; the asker must look at status rather than assume.
	ErrOutcomeUnknown = errors.New("the session's owner did not answer in time; its state is unknown")
	// ErrRejected: the owner answered and said no.
	ErrRejected = errors.New("the session's owner refused")
)

// Ask writes a stop request and waits for the owner's ack. It returns the ack
// on acceptance; the caller then waits for the session to be gone by whatever
// means it has (the registry record disappearing).
func (m *Mailbox) Ask(ctx context.Context, from int, deadline time.Duration) (*Ack, error) {
	if deadline <= 0 {
		deadline = DefaultDeadline
	}
	if err := os.MkdirAll(m.dir, runtimefs.DirPerm); err != nil {
		return nil, err
	}
	req := Request{
		RequestID: uuid.New(), SessionID: m.sessionID, Type: "stop", From: from,
		Deadline: Now().Add(deadline).Unix(), At: Now().Unix(),
	}
	data, _ := json.Marshal(req)
	if err := runtimefs.WriteAtomic(filepath.Join(m.dir, req.RequestID+".request.json"), data, runtimefs.FilePerm); err != nil {
		return nil, err
	}
	until := time.Now().Add(deadline)
	for {
		ack, err := m.readAck(req.RequestID)
		if err == nil {
			if ack.Outcome != Accepted {
				return ack, fmt.Errorf("%w: %s", ErrRejected, ack.Reason)
			}
			return ack, nil
		}
		if time.Now().After(until) {
			return nil, ErrOutcomeUnknown
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(PollInterval):
		}
	}
}

func (m *Mailbox) readAck(requestID string) (*Ack, error) {
	data, err := runtimefs.ReadLimited(filepath.Join(m.dir, requestID+".ack.json"), MaxRequestSize)
	if err != nil {
		return nil, err
	}
	var ack Ack
	if err := json.Unmarshal(data, &ack); err != nil {
		return nil, err
	}
	return &ack, nil
}

// --- the owning side ------------------------------------------------------------

// Pending are the stop requests an owner has not answered yet, oldest first.
// Requests that do not read, name another session or type, or are past their
// deadline are answered with a rejection so the asker learns why; a request
// already answered is skipped.
func (m *Mailbox) Pending(ownerPID int) ([]Request, error) {
	entries, err := runtimefs.ReadDirIfExists(m.dir)
	if err != nil {
		return nil, err
	}
	var out []Request
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".request.json") {
			continue
		}
		id := strings.TrimSuffix(name, ".request.json")
		if _, err := os.Stat(filepath.Join(m.dir, id+".ack.json")); err == nil {
			continue // answered
		}
		req, reason := m.readRequest(filepath.Join(m.dir, name), id)
		if reason != "" {
			_ = m.Answer(id, Ack{Outcome: Rejected, Reason: reason, OwnerPID: ownerPID})
			continue
		}
		out = append(out, *req)
	}
	return out, nil
}

// readRequest validates one request; the reason is empty when it is good.
func (m *Mailbox) readRequest(path, id string) (*Request, string) {
	data, err := runtimefs.ReadLimited(path, MaxRequestSize)
	if err != nil {
		return nil, "unreadable request: " + err.Error()
	}
	var req Request
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, "request is not JSON"
	}
	switch {
	case req.RequestID != id:
		return nil, "request id does not match its file"
	case req.SessionID != m.sessionID:
		return nil, "request names another session"
	case req.Type != "stop":
		return nil, fmt.Sprintf("request type %q is not supported; only stop is", req.Type)
	case req.Deadline > 0 && Now().Unix() > req.Deadline:
		return nil, "request expired before it was read"
	}
	return &req, ""
}

// Answer writes the owner's ack for a request.
func (m *Mailbox) Answer(requestID string, ack Ack) error {
	ack.RequestID, ack.At = requestID, Now().Unix()
	data, _ := json.Marshal(ack)
	return runtimefs.WriteAtomic(filepath.Join(m.dir, requestID+".ack.json"), data, runtimefs.FilePerm)
}

// Watch polls the mailbox until ctx ends and calls onStop once with the first
// acceptable stop request, after acknowledging it. Later requests get
// rejected as duplicates, so an asker whose request arrived second still
// learns the session is already stopping.
func (m *Mailbox) Watch(ctx context.Context, ownerPID int, onStop func(Request)) {
	stopping := false
	for {
		pending, _ := m.Pending(ownerPID)
		for _, req := range pending {
			if stopping {
				_ = m.Answer(req.RequestID, Ack{Outcome: Rejected, Reason: "the session is already stopping", OwnerPID: ownerPID})
				continue
			}
			stopping = true
			_ = m.Answer(req.RequestID, Ack{Outcome: Accepted, OwnerPID: ownerPID})
			onStop(req)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(PollInterval):
		}
	}
}
