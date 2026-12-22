package contractor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

// A partial JSON frame can stay on stdout while the contractor waits for a
// line of input. Keep unparsed bytes visible to the caller as diagnostics.
func mayContinueJSON(data []byte) bool {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return false
	}
	if data[0] != '{' && data[0] != '[' {
		start := bytes.IndexByte(data, '{')
		if start < 0 {
			return false
		}
		data = data[start:]
	}
	var raw json.RawMessage
	return errors.Is(json.NewDecoder(bytes.NewReader(data)).Decode(&raw), io.ErrUnexpectedEOF)
}

func (j *Job) consumeDirectFrame(frame []byte, notify func(Event)) error {
	data := bytes.TrimSpace(frame)
	var console []byte
	if len(data) > 0 && !json.Valid(data) {
		// A direct CLI can print a prompt without a newline before its
		// structured response. Only a complete JSON suffix is a protocol frame.
		start := bytes.IndexByte(data, '{')
		if start > 0 && json.Valid(data[start:]) {
			console, data = data[:start], data[start:]
		} else {
			console, data = frame, nil
		}
	}
	j.mu.Lock()
	_, _ = j.diagnostic.Write(console)
	if len(console) != 0 && console[len(console)-1] != '\n' {
		_ = j.diagnostic.WriteByte('\n')
	}
	j.unframed.Next(len(frame))
	j.mu.Unlock()
	if len(data) == 0 {
		return nil
	}
	return j.accept(data, notify)
}

func (j *Job) canInputLocked() bool {
	return j.literalInput && j.state == "running" && j.request == nil
}

// SendLine sends one line to a direct contractor after the caller has selected
// a response. Structured requests must be answered through their own protocol.
func (j *Job) SendLine(input string, secret bool) error {
	if len(input) > 8192 || strings.ContainsAny(input, "\r\n\x00") {
		return errors.New(i18n.T("contractor_direct_input_invalid", "Enter one line for the contractor."))
	}
	return j.sendDirect(reply{Input: input, rawInput: true}, secret)
}

func (j *Job) ApproveLine() error {
	return j.sendDirect(reply{Approve: true, literal: true}, false)
}

func (j *Job) sendDirect(response reply, secret bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.canInputLocked() {
		select {
		case j.answer <- response:
			j.updatedAt = time.Now()
			if secret && response.Input != "" {
				j.secrets = append(j.secrets, response.Input)
			}
			return nil
		default:
		}
	}
	return errors.New(i18n.T("contractor_direct_input_unavailable", "This job cannot accept a direct reply. Check whether it has a pending request or has finished."))
}
