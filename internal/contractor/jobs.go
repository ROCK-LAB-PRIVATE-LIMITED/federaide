package contractor

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

//go:embed claude_sdk.mjs
var claudeSDKBridge string

type Owner struct{ Team, Chat, Agent, Worker string }

type Request struct {
	UserOnly bool   `json:"user_only,omitempty"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Prompt   string `json:"prompt"`
	Secret   bool   `json:"secret,omitempty"`
}

func (r Request) NeedsUserDecision() bool { return r.Kind == "approval" || r.UserOnly || r.Secret }

type OutputPage struct {
	Direction  string `json:"direction"`
	Stream     string `json:"stream"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset,omitempty"`
}

type Snapshot struct {
	Page              *OutputPage `json:"page,omitempty"`
	ID                string      `json:"job_id"`
	State             string      `json:"state"`
	Contractor        string      `json:"contractor,omitempty"`
	Harness           string      `json:"harness,omitempty"`
	Output            string      `json:"output,omitempty"`
	Diagnostic        string      `json:"diagnostic,omitempty"`
	CanResume         bool        `json:"can_resume,omitempty"`
	ResumeRef         string      `json:"resume_ref,omitempty"`
	Folder            string      `json:"folder,omitempty"`
	UsageLimit        *UsageLimit `json:"usage_limit,omitempty"`
	CanInterject      bool        `json:"can_interject,omitempty"`
	CanInput          bool        `json:"can_input,omitempty"`
	Request           *Request    `json:"request,omitempty"`
	UpdatedAt         time.Time   `json:"updated_at,omitzero"`
	UpdatedSecondsAgo *int64      `json:"updated_seconds_ago,omitempty"`
}

// SecondsSinceUpdate leaves an unknown timestamp absent and tolerates clock skew.
func SecondsSinceUpdate(now, updated time.Time) *int64 {
	if updated.IsZero() {
		return nil
	}
	seconds := int64(max(0, now.Sub(updated)) / time.Second)
	return &seconds
}

type Event struct {
	ID    string
	State string
}

type Activity struct {
	ID, Name string
	Waiting  bool
}

type Job struct {
	secrets             []string
	ID                  string
	owner               Owner
	profile             Profile
	folder              string
	background          bool
	cancel              context.CancelFunc
	done                chan struct{}
	signals             chan struct{}
	mu                  sync.Mutex
	state               string
	updatedAt           time.Time
	output, diagnostic  bytes.Buffer
	unframed            bytes.Buffer
	request             *Request
	seenRequests        map[string]bool
	answer              chan reply
	claimedRequest      string
	sessionID, resumeID string
	resumed             bool
	trackingForgotten   bool
	interject           func(context.Context, string) error
	literalInput        bool
	usageLimit          *UsageLimit
}
type reply struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Input    string `json:"input,omitempty"`
	Approve  bool   `json:"approve"`
	approval bool
	literal  bool
	rawInput bool
}

type Manager struct {
	mu   sync.Mutex
	jobs map[string]*Job
	next atomic.Uint64
}

func (m *Manager) Start(ctx context.Context, p Profile, owner Owner, folder, prompt string, background bool, notify func(Event)) (*Job, error) {
	return m.StartWithFallback(ctx, p, owner, folder, prompt, background, notify, false)
}

func (m *Manager) StartWithFallback(ctx context.Context, p Profile, owner Owner, folder, prompt string, background bool, notify func(Event), lineFallback bool) (*Job, error) {
	return m.start(ctx, p, owner, folder, prompt, "", background, notify, lineFallback)
}

func (m *Manager) start(ctx context.Context, p Profile, owner Owner, folder, prompt, resumeID string, background bool, notify func(Event), lineFallback bool) (*Job, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(prompt) == 0 || len(prompt) > 65536 {
		return nil, errors.New(i18n.T("contractor_error_invalid_task_length", "invalid task length"))
	}
	lifetime := p.TimeoutSeconds
	if lifetime == 0 {
		lifetime = 600
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(lifetime)*time.Second)
	j := &Job{ID: "contractor-" + strconv.FormatUint(m.next.Add(1), 10), owner: owner, profile: p, folder: folder,
		background: background, resumeID: resumeID, sessionID: resumeID, cancel: cancel, done: make(chan struct{}), signals: make(chan struct{}, 1), state: "running",
		answer: make(chan reply, 1), seenRequests: make(map[string]bool)}
	if err := m.launch(ctx, run, j, prompt, notify, lineFallback); err != nil {
		cancel()
		return nil, err
	}
	return j, nil
}

func (m *Manager) launch(startContext, ctx context.Context, j *Job, prompt string, notify func(Event), lineFallback bool) error {
	p := j.profile
	args := make([]string, 0, len(p.Arguments))
	inArg := false
	for _, arg := range p.Arguments {
		if arg == "{prompt}" {
			arg, inArg = prompt, true
		}
		args = append(args, arg)
	}
	if p.Format == "claude-sdk" {
		args = append([]string{"--input-type=module", "-e", claudeSDKBridge, "--"}, args...)
	}
	customJSON := p.Format == "json" && (p.ApprovalReply != "" || p.DenialReply != "")
	protocol := p.Format == "protocol" || p.Format == "claude-sdk"
	server := p.Format == "codex-app-server" || p.Format == "claude-cli" || p.Format == "acp"
	// Preserve EOF-based stdin for direct CLIs that read their task to EOF.
	customReply := p.ApprovalReply != "" || p.DenialReply != ""
	j.literalInput = p.SupportsLiteralApproval() && !protocol && (customJSON || (inArg && (lineFallback || customReply)))
	if (protocol || server) && inArg {
		return errors.New(i18n.T("contractor_error_protocol_profiles_send_the_task_over_stdin", "protocol profiles send the task over stdin"))
	}
	if p.Format == "claude-cli" {
		args = append(args, "--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
			"--permission-prompt-tool", "stdio", "--include-partial-messages")
		if j.resumeID != "" {
			args = append(args, "--resume="+j.resumeID)
		} else if !j.resumableChat() {
			args = append(args, "--no-session-persistence")
		}
	}
	cmd := exec.CommandContext(ctx, p.Executable, args...)
	cmd.Dir = j.folder
	cmd.WaitDelay = 2 * time.Second
	configureProcess(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var output io.Reader = io.TeeReader(stdout, writerFunc(func(data []byte) (int, error) {
		j.mu.Lock()
		j.updatedAt = time.Now()
		j.mu.Unlock()
		return len(data), nil
	}))
	var diagnostic io.Writer = writerFunc(func(p []byte) (int, error) {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.updatedAt = time.Now()
		return j.diagnostic.Write(p)
	})
	if j.literalInput && p.Format != "text" {
		output = io.TeeReader(output, writerFunc(func(data []byte) (int, error) {
			j.mu.Lock()
			defer j.mu.Unlock()
			return j.unframed.Write(data)
		}))
	}
	cmd.Stderr = diagnostic
	var stdin io.WriteCloser
	if protocol || server || j.literalInput {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			_ = stdout.Close()
			return err
		}
	} else if !inArg {
		cmd.Stdin = strings.NewReader(prompt)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.resumeID != "" {
		for _, current := range m.jobs {
			if current.profile.Format != j.profile.Format || current.folder != j.folder {
				continue
			}
			current.mu.Lock()
			same := current.sessionID == j.resumeID || current.resumeID == j.resumeID
			current.mu.Unlock()
			if same {
				select {
				case <-current.Done():
				default:
					_ = stdout.Close()
					if stdin != nil {
						_ = stdin.Close()
					}
					return errors.New(i18n.T("contractor_thread_busy", "This contractor thread already has a running turn."))
				}
			}
		}
	}
	if len(m.jobs) >= 64 {
		var oldest uint64 = ^uint64(0)
		var expired string
		for id, candidate := range m.jobs {
			select {
			case <-candidate.done:
				n, _ := strconv.ParseUint(strings.TrimPrefix(id, "contractor-"), 10, 64)
				if n < oldest {
					oldest, expired = n, id
				}
			default:
			}
		}
		if expired == "" {
			return errors.New(i18n.T("contractor_error_too_many_running_contractors", "too many running contractors"))
		}
		delete(m.jobs, expired)
	}
	if err := startContext.Err(); err != nil {
		_ = stdout.Close()
		if stdin != nil {
			_ = stdin.Close()
		}
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	j.mu.Lock()
	j.updatedAt = time.Now()
	j.mu.Unlock()
	if m.jobs == nil {
		m.jobs = make(map[string]*Job)
	}
	m.jobs[j.ID] = j
	if notify != nil {
		notify(Event{j.ID, "started"})
	}
	if protocol || j.literalInput {
		go j.send(ctx, stdin, prompt, j.literalInput, inArg)
	}
	go func() {
		defer j.cancel()
		var readErr error
		switch p.Format {
		case "codex-app-server":
			readErr = j.codexServer(ctx, stdin, output, prompt, notify)
		case "claude-cli":
			readErr = j.claudeCLI(ctx, stdin, output, prompt, notify)
		case "acp":
			readErr = j.acp(ctx, stdin, output, prompt, notify)
		default:
			readErr = j.read(output, notify)
		}
		if server {
			_ = stdin.Close()
		}
		if readErr != nil || server {
			_ = cmd.Cancel()
		}
		exitErr := cmd.Wait()
		var status *exec.ExitError
		blocked := !server && p.PermissionExitCode > 0 && errors.As(exitErr, &status) && status.ExitCode() == p.PermissionExitCode
		j.mu.Lock()
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			j.state = "timed_out"
		case ctx.Err() != nil:
			j.state = "cancelled"
		case blocked || errors.Is(readErr, errPermissionUnavailable):
			j.state = "permission_unavailable"
			message := i18n.T("contractor_permission_unavailable", "Permission required and could not be surfaced.")
			if readErr != nil {
				message = strings.Replace(readErr.Error(), errPermissionUnavailable.Error(), message, 1)
			}
			_, _ = j.diagnostic.Write([]byte("\n" + message))
		case readErr != nil:
			j.state = "failed"
			_, _ = j.diagnostic.Write([]byte(readErr.Error()))
		case j.request != nil:
			j.state = "permission_unavailable"
		case j.state == "permission_unavailable" || j.state == "failed" || j.state == "rate_limited":
		case exitErr != nil && !server:
			j.state = "failed"
			_, _ = j.diagnostic.Write([]byte("\n" + exitErr.Error()))
		case (p.Format == "protocol" || p.Format == "claude-sdk" || server || p.Format == "claude" || p.Format == "codex" || p.Format == "json" || p.Format == "hermes") && j.state != "result":
			j.state = "failed"
			_, _ = j.diagnostic.Write([]byte("\nNo complete structured result."))
		default:
			j.state = "completed"
		}
		state := j.state
		j.request = nil
		j.updatedAt = time.Now()
		close(j.done)
		j.mu.Unlock()
		if notify != nil {
			notify(Event{j.ID, state})
		}
	}()
	return nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func (j *Job) send(ctx context.Context, w io.WriteCloser, prompt string, literalInput, inArg bool) {
	defer w.Close()
	enc := json.NewEncoder(w)
	var err error
	switch {
	case literalInput && !inArg:
		_, err = fmt.Fprintln(w, prompt)
	case !literalInput:
		err = enc.Encode(map[string]string{"type": "task", "prompt": prompt})
	}
	if err != nil {
		j.cancel()
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-j.done:
			return
		case r := <-j.answer:
			customReply := j.profile.ApprovalReply != "" || j.profile.DenialReply != ""
			if r.rawInput {
				_, err = fmt.Fprintln(w, r.Input)
			} else if r.literal || (r.approval && customReply) {
				_, err = fmt.Fprintln(w, j.profile.approvalLine(r.Approve))
			} else {
				err = enc.Encode(r)
			}
			if err != nil {
				j.cancel()
				return
			}
		}
	}
}

func (j *Job) read(r io.Reader, notify func(Event)) error {
	if j.profile.Format == "text" {
		_, err := io.Copy(writerFunc(func(p []byte) (int, error) {
			j.mu.Lock()
			defer j.mu.Unlock()
			return j.output.Write(p)
		}), r)
		return err
	}
	if !j.literalInput && (j.profile.Format == "json" || j.profile.Format == "claude") {
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}

		return j.accept(data, notify)
	}
	reader := bufio.NewReader(r)
	var pending []byte
	for {
		line, err := reader.ReadBytes('\n')
		if j.literalInput {
			pending = append(pending, line...)
			if err == nil && mayContinueJSON(pending) && !json.Valid(pending) {
				continue
			}
			if parseErr := j.consumeDirectFrame(pending, notify); parseErr != nil {
				return parseErr
			}
			pending = pending[:0]
		} else if len(bytes.TrimSpace(line)) != 0 {
			if parseErr := j.accept(line, notify); parseErr != nil {
				return parseErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (j *Job) accept(raw []byte, notify func(Event)) error {
	var msg struct {
		ExitCode          *int                        `json:"exit_code"`
		Error             json.RawMessage             `json:"error"`
		Type              string                      `json:"type"`
		Subtype           string                      `json:"subtype"`
		Text              string                      `json:"text"`
		Result            json.RawMessage             `json:"result"`
		Structured        json.RawMessage             `json:"structured_output"`
		PermissionDenials []json.RawMessage           `json:"permission_denials"`
		IsError           bool                        `json:"is_error"`
		Item              struct{ Type, Text string } `json:"item"`
		Request
	}
	if !json.Valid(raw) {
		return errors.New(i18n.T("contractor_error_invalid_structured_contractor_output", "invalid structured contractor output"))
	}
	if j.profile.Format == "json" && !j.literalInput {
		j.setResult(string(raw), "result")
		return nil
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return err
	}
	switch j.profile.Format {
	case "codex":
		if msg.Type == "item.completed" && msg.Item.Type == "agent_message" {
			j.setResult(msg.Item.Text, "running")
		}
		if msg.Type == "turn.completed" {
			j.setResult("", "result")
		}
		if msg.Type == "turn.failed" || msg.Type == "error" {
			j.setResult("", "failed")
		}
	case "claude":
		if msg.Type != "result" {
			return errors.New(i18n.T("contractor_error_claude_output_is_missing_its_result_event", "Claude output is missing its result event"))
		}
		switch {
		case len(msg.PermissionDenials) != 0:
			j.setResult("", "permission_unavailable")
		case msg.IsError || msg.Subtype != "success":
			j.setResult("", "failed")
		default:
			body := msg.Structured
			if len(body) == 0 || string(body) == "null" {
				body = msg.Result
			}
			text := string(body)
			_ = json.Unmarshal(body, &text)
			j.setResult(text, "result")
		}
	case "hermes":
		if msg.Type == "result" {
			if msg.ExitCode == nil {
				return errors.New(i18n.T("contractor_hermes_result_invalid", "Hermes returned a result without an exit status."))
			}
			if *msg.ExitCode != 0 {
				j.setResult(msg.Text, "failed")
				j.mu.Lock()
				if len(msg.Error) > 0 && string(msg.Error) != "null" {
					diagnostic := string(msg.Error)
					_ = json.Unmarshal(msg.Error, &diagnostic)
					_, _ = j.diagnostic.Write([]byte(diagnostic))
				}
				j.mu.Unlock()
			} else {
				j.setResult(msg.Text, "result")
			}
		}
	case "json":
		switch msg.Type {
		case "request":
			return j.publishRequest(msg.Request, notify)
		case "progress":
			j.setResult(msg.Text, "running")
		case "permission_unavailable":
			j.setResult(msg.Text, "permission_unavailable")
		case "error":
			j.setResult(msg.Text, "failed")
		default:
			j.setResult(string(raw), "result")
		}
	case "protocol", "claude-sdk":
		switch msg.Type {
		case "progress":
			return nil
		case "result":
			j.setResult(msg.Text, "result")
		case "error":
			j.setResult(msg.Text, "failed")
		case "permission_unavailable":
			j.setResult(msg.Text, "permission_unavailable")
		case "request":
			return j.publishRequest(msg.Request, notify)
		default:
			return fmt.Errorf("unknown contractor event %q", msg.Type)
		}
	}
	return nil
}

func (j *Job) publishRequest(req Request, notify func(Event)) error {
	if j.profile.EffectiveApprovalMode() == ApprovalStop && req.NeedsUserDecision() {
		return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.T("contractor_approval_stopped", "This contractor profile stops the job when it requests permission or user input."))
	}
	if req.ID == "" || len(req.ID) > 128 || strings.ContainsAny(req.ID, "\t\n") || SafeText(req.ID) != req.ID || (req.Kind != "input" && req.Kind != "approval") {
		return errors.New(i18n.T("contractor_error_invalid_contractor_request", "invalid contractor request"))
	}
	if req.Kind == "approval" && strings.TrimSpace(SafeText(req.Prompt)) == "" {
		return fmt.Errorf("%w %s", errPermissionUnavailable, i18n.T("contractor_approval_missing_details", "The contractor sent an approval request without details."))
	}
	j.mu.Lock()
	if j.request != nil || j.seenRequests[req.ID] || len(j.seenRequests) >= 1000 || j.state != "running" {
		j.mu.Unlock()
		return errors.New(i18n.T("contractor_error_unexpected_contractor_request", "unexpected contractor request"))
	}
	j.seenRequests[req.ID] = true
	j.request = &req
	j.mu.Unlock()
	j.signal()
	if notify != nil {
		notify(Event{j.ID, "waiting"})
	}
	return nil
}

func (j *Job) setResult(text, state string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state == "failed" || j.state == "permission_unavailable" {
		return
	}
	if text != "" {
		j.output.Reset()
		_, _ = j.output.Write([]byte(text))
	}
	j.state = state
}

func (j *Job) signal() {
	select {
	case j.signals <- struct{}{}:
	default:
	}
}

func (m *Manager) Find(id string, owner Owner, profile Profile) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil || !j.owns(owner) || j.profile.Fingerprint("") != profile.Fingerprint("") {
		return nil
	}
	return j
}

// Active returns display metadata without collecting prompts or command output.
func (m *Manager) Active(team string) []Activity {
	if team == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var active []Activity
	for _, j := range m.jobs {
		if j.owner.Team != team {
			continue
		}
		j.mu.Lock()
		select {
		case <-j.done:
		default:
			active = append(active, Activity{ID: j.ID, Name: j.profile.Name, Waiting: j.request != nil})
		}
		j.mu.Unlock()
	}
	return active
}

func (j *Job) owns(caller Owner) bool {
	if caller == j.owner {
		return true
	}
	owner := j.owner
	owner.Worker = ""
	return j.background && caller == owner
}

func (j *Job) Snapshot() Snapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	state := j.state
	if state == "result" {
		state = "running"
	}
	if state == "rate_limited" {
		select {
		case <-j.done:
		default:
			state = "running"
		}
	}
	if j.request != nil {
		state = "waiting"
	}
	snapshot := Snapshot{ID: j.ID, State: state, Output: j.output.String(), Diagnostic: j.diagnostic.String(), Request: j.request, UsageLimit: j.usageLimit,
		Contractor: j.profile.Name, Harness: j.profile.Harness(),
		UpdatedAt: j.updatedAt, UpdatedSecondsAgo: SecondsSinceUpdate(time.Now(), j.updatedAt),
		CanResume: j.canResumeLocked(), CanInput: j.canInputLocked(), CanInterject: j.interject != nil && j.state == "running" && j.request == nil}
	if j.request != nil {
		req := *j.request
		req.Prompt = SafeText(j.redact(req.Prompt))
		snapshot.Request = &req
	}
	snapshot.Output = SafeText(j.redact(snapshot.Output))
	snapshot.Diagnostic = SafeText(j.redact(snapshot.Diagnostic + j.unframed.String()))
	return snapshot
}

func (j *Job) Wait(ctx context.Context, wait time.Duration) Snapshot {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		snap := j.Snapshot()
		if snap.State != "running" {
			return snap
		}
		select {
		case <-j.done:
			return j.Snapshot()
		case <-j.signals:
		case <-timer.C:
			return j.Snapshot()
		case <-ctx.Done():
			return j.Snapshot()
		}
	}
}

func (j *Job) Reply(id, input string, approve, fromUser bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	req := j.request
	if req == nil || req.ID != id {
		return errors.New(i18n.T("contractor_error_contractor_request_is_no_longer_pending", "contractor request is no longer pending"))
	}
	if len(input) > 8192 || (!fromUser && (req.Kind == "approval" || req.Secret || req.UserOnly)) {
		return errors.New(i18n.T("contractor_error_this_contractor_request_requires_a_user_response", "this contractor request requires a user response"))
	}
	if req.Secret && input != "" {
		j.secrets = append(j.secrets, input)
	}
	j.answer <- reply{ID: id, Type: "reply", Input: input, Approve: approve, approval: req.Kind == "approval", literal: req.Kind == "approval" && j.literalInput && j.profile.Format == "json"}
	j.request = nil
	j.updatedAt = time.Now()
	return nil
}

func (j *Job) redact(text string) string {
	for _, secret := range j.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

func (j *Job) Stop()                 { j.cancel() }
func (j *Job) Done() <-chan struct{} { return j.done }

func (m *Manager) Close(match func(Owner, bool) bool) {
	m.stopMatching(match, true)
}

func (m *Manager) Stop(match func(Owner, bool) bool) {
	m.stopMatching(match, false)
}

func (m *Manager) stopMatching(match func(Owner, bool) bool, forget bool) {
	m.mu.Lock()
	var closing []*Job
	for id, j := range m.jobs {
		if match(j.owner, j.background) {
			if forget {
				delete(m.jobs, id)
			}
			closing = append(closing, j)
			j.Stop()
		}
	}
	m.mu.Unlock()
	for _, j := range closing {
		<-j.Done()
	}
}
