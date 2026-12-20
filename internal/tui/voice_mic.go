package tui

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/elevenlabs"
	"github.com/rock-lab/fedlite/internal/voxfederaide"
	"github.com/rock-lab/fedlite/internal/session"
)

const (
	directRelease = 900 * time.Millisecond
	releaseGrace  = 100 * time.Millisecond
)

type micCapture struct {
	scope           *session.SessionManager
	agent           string
	cancel, release context.CancelFunc
	generation      uint64
	phase           string
	paused          bool
	dictating       bool
	transcribing    bool
	level           *micMeter
}

type micKeyHold struct {
	key        tea.KeyType
	last       time.Time
	releasedAt time.Time
	enhanced   bool
	toggle     bool
	generation uint64
}

type micReleaseTick uint64

type micEvent struct {
	generation uint64
	action     string
	text       string
	err        error
}

var defaultVoiceTriggers = map[string]string{
	"start": "AGENT, ASSISTANT, COMPUTER", "stop": "STOP LISTENING, END DICTATION",
	"send": "EXECUTE, FINISH, SEND IT", "delete": "DELETE LAST, REMOVE LAST, SCRAP THAT",
	"agent": "ATTENTION",
}

var defaultVoiceVAD = map[string]float64{"energy": 0.005, "silence": 1.2, "preroll": 0.5, "minimum": 0.4}

func setVoiceVAD(gs *config.GlobalSettings, key, value string) bool {
	n, err := strconv.ParseFloat(value, 64)
	if _, ok := defaultVoiceVAD[key]; !ok || err != nil || math.IsNaN(n) || n < 0 || n > 5 || key == "energy" && n > 1 {
		return false
	}
	if gs.VoxFederaideVAD == nil {
		gs.VoxFederaideVAD = map[string]float64{}
	}
	gs.VoxFederaideVAD[key] = n
	return true
}

func micVAD(gs config.GlobalSettings, key string) float64 {
	if value, ok := gs.VoxFederaideVAD[key]; ok {
		return value
	}
	return defaultVoiceVAD[key]
}

func micTrigger(gs config.GlobalSettings, key string) string {
	if value, ok := gs.VoxFederaideTriggers[key]; ok {
		return value
	}
	return defaultVoiceTriggers[key]
}

func microphoneModel(gs config.GlobalSettings) string {
	if gs.VoiceSTTProvider == elevenlabs.Provider {
		if gs.ElevenLabsSTTModel == "" || gs.ElevenLabsSTTModel == "scribe_v1" {
			return elevenlabs.DefaultSTTModel
		}
		return gs.ElevenLabsSTTModel
	}
	if gs.VoxFederaideSTTModel == "" {
		return "tiny"
	}
	return gs.VoxFederaideSTTModel
}

func (m *Model) stopMic() {
	if m.mic.cancel != nil {
		m.mic.cancel()
	}
	m.mic = micCapture{generation: m.mic.generation + 1, paused: m.mic.paused}
}

func (m *Model) beginMic(phase string) context.Context {
	m.stopMic()
	ctx, cancel := context.WithCancel(context.Background())
	m.mic.scope, m.mic.cancel, m.mic.phase = m.orch.Sessions.Scope(), cancel, phase
	m.mic.agent = m.orch.ActiveAgent().Name
	m.mic.level = new(micMeter)
	m.syncLayout()
	return ctx
}

func (m *Model) reserveMic() (<-chan struct{}, chan struct{}) {
	previous := m.micCaptureDone
	done := make(chan struct{})
	m.micCaptureDone = done
	return previous, done
}

func waitMic(ctx context.Context, previous <-chan struct{}) bool {
	if previous != nil {
		<-previous
	}
	return ctx.Err() == nil
}

func (m *Model) hotwordEnabled(gs config.GlobalSettings) bool {
	return gs.VoiceSTTProvider != elevenlabs.Provider && (m.micTest || gs.VoxFederaideSTTEnabled && gs.VoxFederaideHotword)
}

func (m *Model) holdMic(key tea.KeyType, enhanced, repeat bool) tea.Cmd {
	held := &m.micHold
	if held.key != 0 && (!held.toggle || held.key == key) {
		if held.key == key {
			held.last = time.Now()
			held.releasedAt = time.Time{}
			held.enhanced = held.enhanced || enhanced
		}
		return nil
	}
	if repeat {
		return nil
	}
	if iphoneMode.Load() || m.mode != modeChat || m.overlay != overlayNone || m.orch.Keystore.NeedsUnlock() {
		return nil
	}
	gs := sttSettings(config.LoadGlobalSettings())
	if m.hotwordEnabled(gs) {
		*held = micKeyHold{key: key, last: time.Now(), enhanced: enhanced, toggle: true, generation: held.generation + 1}
		var release tea.Cmd
		if !enhanced {
			release = voiceReleaseAfter(held.generation, directRelease)
		}
		if m.hotwordMuted || m.mic.paused {
			m.hotwordMuted, m.mic.paused = false, false
			m.syncLayout()
			return tea.Batch(release, m.maybeWakeword())
		}
		m.hotwordMuted = true
		m.stopMic()
		m.syncLayout()
		return release
	}
	if !gs.VoxFederaideSTTEnabled && !m.micTest {
		return m.showToast(toastInfo, uiText("voice_stt_disabled"))
	}
	if m.mic.phase == "transcribing" {
		return nil
	}
	m.stopVoice()
	ctx := m.beginMic("hold")
	capture, release := context.WithCancel(ctx)
	m.mic.release = release
	*held = micKeyHold{key: key, last: time.Now(), enhanced: enhanced, generation: held.generation + 1}
	scope, gen, keys := m.mic.scope, m.mic.generation, m.orch.Keystore
	team := m.orch.Paths.TeamDir()
	level := m.mic.level
	previous, done := m.reserveMic()
	return tea.Batch(voiceReleaseAfter(held.generation, releaseGrace), func() tea.Msg {
		defer release()
		recording := make([]byte, 0, 32000)
		recordCtx, end := context.WithTimeout(capture, 120*time.Second)
		var err error
		if waitMic(recordCtx, previous) {
			err = voxfederaide.Record(recordCtx, gs.VoxFederaideMicDevice, func(frame []byte) error {
				recording = append(recording, frame...)
				updateMicLevel(level, voiceEnergy(frame))
				return nil
			})
		}
		close(done)
		end()
		action := "append"
		if gs.VoxFederaideSend {
			action = "submit"
		}
		event := micEvent{generation: gen, action: action, err: err}
		if err == nil && ctx.Err() == nil && len(recording) > 3200 {
			tx, stop := context.WithTimeout(ctx, 3*time.Minute)
			event.text, event.err = transcribeMic(tx, gs, keys, team, recording)
			stop()
		}
		event.action = "direct-" + event.action
		return sessionHookMsg{session: scope, msg: event}
	})
}

func voiceReleaseAfter(generation uint64, delay time.Duration) tea.Cmd {
	return tea.Tick(delay, func(time.Time) tea.Msg { return micReleaseTick(generation) })
}

func (m *Model) releaseMic(tick micReleaseTick) tea.Cmd {
	held := &m.micHold
	if held.generation != uint64(tick) || held.key == 0 {
		return nil
	}
	if !held.releasedAt.IsZero() {
		if remaining := time.Until(held.releasedAt.Add(releaseGrace)); remaining > 0 {
			return voiceReleaseAfter(uint64(tick), remaining)
		}
	} else {
		if held.enhanced {
			return voiceReleaseAfter(uint64(tick), directRelease)
		}
		if remaining := time.Until(held.last.Add(directRelease)); remaining > 0 {
			return voiceReleaseAfter(uint64(tick), remaining)
		}
	}
	*held = micKeyHold{generation: held.generation + 1}
	if m.mic.phase == "hold" {
		m.finishHold()
	}
	return nil
}

func (m *Model) releaseMicKey(key tea.KeyType) tea.Cmd {
	held := &m.micHold
	if held.key != key {
		return nil
	}
	if held.toggle {
		*held = micKeyHold{generation: held.generation + 1}
		return nil
	}
	held.releasedAt = time.Now()
	held.generation++
	return voiceReleaseAfter(held.generation, releaseGrace)
}

func (m *Model) finishHold() {
	m.mic.release()
	m.mic.phase = "transcribing"
	m.mic.transcribing = true
	m.sttSpinner = 0
	m.syncLayout()
}

func transcribeMic(ctx context.Context, gs config.GlobalSettings, keys *config.Keystore, team string, pcm []byte) (string, error) {
	if gs.VoiceSTTProvider == elevenlabs.Provider {
		return transcribeElevenLabs(ctx, gs, keys, team, voxfederaide.WAV(pcm))
	}
	client, err := openSTTClient(ctx, gs, keys)
	if err != nil {
		return "", err
	}
	defer client.Close()
	return client.TranscribeWAV(ctx, microphoneModel(gs), voxfederaide.WAV(pcm))
}

func transcribeElevenLabs(ctx context.Context, gs config.GlobalSettings, keys *config.Keystore, team string, wav []byte) (string, error) {
	key, err := teamElevenLabsKey(keys, team)
	if errors.Is(err, config.ErrSecretNotFound) {
		return "", errors.New(uiText("elevenlabs_key_needed"))
	}
	if err != nil {
		return "", err
	}
	client, err := elevenlabs.NewClient(key)
	if err != nil {
		return "", err
	}
	return client.Transcribe(ctx, wav, microphoneModel(gs))
}

func (m *Model) handleMicTest(args []string) tea.Cmd {
	if iphoneMode.Load() {
		return m.showToast(toastWarn, uiText("voice_iphone_unavailable"))
	}
	if len(args) > 0 && strings.EqualFold(args[0], "stop") {
		m.micTest = false
		m.stopMic()
		m.syncLayout()
		return m.maybeWakeword()
	}
	m.stopVoice()
	m.stopMic()
	m.micTest, m.mic.paused = true, false
	gs := sttSettings(config.LoadGlobalSettings())
	if gs.VoiceSTTProvider == elevenlabs.Provider {
		m.appendLog(uiText("voice_mictest_title"), uiText("voice_elevenlabs_mictest"))
		m.syncLayout()
		return m.maybeWakeword()
	}
	m.appendLog(uiText("voice_mictest_title"), fmt.Sprintf(uiText("voice_mictest_info"), microphoneModel(gs),
		micTrigger(gs, "start"), micTrigger(gs, "stop"), micTrigger(gs, "send"), micTrigger(gs, "delete"),
		micTrigger(gs, "agent"), gs.VoxFederaideMicDevice, micVAD(gs, "energy"), micVAD(gs, "silence"),
		micVAD(gs, "preroll"), micVAD(gs, "minimum")))
	m.syncLayout()
	return m.maybeWakeword()
}

func (m *Model) maybeWakeword() tea.Cmd {
	if iphoneMode.Load() || m.mode != modeChat || m.overlay != overlayNone ||
		m.mic.phase != "" || m.micHold.key != 0 && !m.micHold.toggle || m.mic.paused || m.voice.cancel != nil || m.voicePreview || m.orch.Keystore.NeedsUnlock() {
		return nil
	}
	global := config.LoadGlobalSettings()
	gs := sttSettings(global)
	eleven := gs.VoiceSTTProvider == elevenlabs.Provider
	hotword := m.hotwordEnabled(gs)
	if hotword && m.hotwordMuted || !m.micTest && !hotword {
		return nil
	}
	ctx := m.beginMic("connecting")
	scope, gen, keys := m.mic.scope, m.mic.generation, m.orch.Keystore
	targets := map[string]string{"TEAM": "@team", "ROOM": "@room"}
	for _, agent := range m.orch.Agents.AllAgents() {
		target := "@" + agent.Name
		targets[voiceWords(agent.Name)] = target
	}
	hooks, testing, level := m.hooks, m.micTest, m.mic.level
	previous, done := m.reserveMic()
	return func() tea.Msg {
		defer close(done)
		if !waitMic(ctx, previous) {
			return nil
		}
		report := func(action, text string, err error) {
			hooks.send(sessionHookMsg{session: scope, msg: micEvent{gen, action, text, err}})
		}
		if eleven {
			ready := false
			err := voxfederaide.Record(ctx, gs.VoxFederaideMicDevice, func(frame []byte) error {
				if !ready {
					report("ready", "", nil)
					ready = true
				}
				updateMicLevel(level, voiceEnergy(frame))
				return nil
			})
			return sessionHookMsg{session: scope, msg: micEvent{gen, "ended", "", err}}
		}
		err := streamWakewords(ctx, gs, keys, targets, testing, level, report)
		return sessionHookMsg{session: scope, msg: micEvent{gen, "ended", "", err}}
	}
}

type wakewordDictation struct {
	pcm            []byte
	action, target string
	sequence       uint64
}

func transcribeWakewordDictation(ctx context.Context, gs config.GlobalSettings, jobs <-chan wakewordDictation,
	transcribe func(context.Context, wakewordDictation) (string, error), report func(string, string, error),
) {
	var lastPrefixed uint64
	for {
		var job wakewordDictation
		select {
		case <-ctx.Done():
			return
		case job = <-jobs:
			if ctx.Err() != nil {
				return
			}
		}
		text := ""
		if len(job.pcm) > 0 {
			report("stt-start", "", nil)
			tx, stop := context.WithTimeout(ctx, 30*time.Second)
			var err error
			text, err = transcribe(tx, job)
			stop()
			if ctx.Err() != nil {
				return
			}
			report("stt-end", "", nil)
			if err != nil {
				report("", "", err)
				text = ""
			}
			prefixTarget := job.target != "" && job.sequence != lastPrefixed
			if prefixTarget {
				text = trimLeadingVoicePhrase(text, micTrigger(gs, "agent")+" "+strings.TrimPrefix(job.target, "@"))
			}
			text = trimVoiceTrigger(gs, text)
			if prefixTarget && text != "" {
				text, lastPrefixed = job.target+" "+text, job.sequence
			}
		}
		if text != "" || job.action != "append" {
			report(job.action, text, nil)
		}
	}
}

func streamWakewords(ctx context.Context, gs config.GlobalSettings, keys *config.Keystore, targets map[string]string,
	testing bool, level *micMeter,
	report func(string, string, error)) error {
	client, err := openSTTClient(ctx, gs, keys)
	if err != nil {
		return err
	}
	defer client.Close()
	wire, err := client.Wakeword(ctx)
	if err != nil {
		return err
	}
	defer wire.Close()

	listen, cancel := context.WithCancel(ctx)
	defer cancel()
	names := make([]string, 0, len(targets))
	for name := range targets {
		if name != "" && len([]rune(name)) <= 80 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	names = names[:min(64, len(names))]
	if err := wire.Configure(listen, gs.VoxFederaideTriggers, names); err != nil {
		return err
	}
	results := make(chan voxfederaide.WakewordEvent, 16)
	readError := make(chan error, 1)
	go func() {
		for {
			event, err := wire.Read(listen)
			if err != nil {
				readError <- err
				cancel()
				return
			}
			select {
			case results <- event:
			case <-listen.Done():
				return
			}
		}
	}()
	var recording, pre []byte
	var recordingActive, started bool
	var target string
	var targetDeadline time.Time
	var sequence uint64
	var quiet int
	var signalBytes int
	var peak float64
	const pcmSecond = 32000
	preBytes := int(micVAD(gs, "preroll") * pcmSecond)
	silence := int(micVAD(gs, "silence") * pcmSecond)
	minimum := int(micVAD(gs, "minimum") * pcmSecond)
	invocation := voiceWords(micTrigger(gs, "agent"))
	dictation := make(chan wakewordDictation, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		transcribeWakewordDictation(listen, gs, dictation, func(ctx context.Context, job wakewordDictation) (string, error) {
			return client.TranscribeWAV(ctx, microphoneModel(gs), voxfederaide.WAV(job.pcm))
		}, report)
	}()
	defer func() {
		cancel()
		<-done
	}()
	flush := func(action string) {
		targetDeadline = time.Time{}
		job := wakewordDictation{action: action, target: target, sequence: sequence}
		if len(recording) >= max(3200, minimum) {
			job.pcm = recording
		}
		recording, quiet = nil, 0
		if job.pcm == nil && action == "append" {
			return
		}
		select {
		case dictation <- job:
		case <-listen.Done():
		}
	}

	err = voxfederaide.Record(listen, gs.VoxFederaideMicDevice, func(frame []byte) error {
		if err := wire.Send(listen, frame); err != nil {
			return err
		}
		if !started {
			started = true
			report("ready", "", nil)
		}
		select {
		case event := <-results:
			if testing && strings.TrimSpace(event.Text) != "" {
				report("partial", event.Text, nil)
			}
			action, invoked := event.Action, targets[event.Target]
			if action == "start" && recordingActive && invoked != "" && time.Now().Before(targetDeadline) {
				target, targetDeadline = invoked, time.Time{}
				report("trigger-start", target, nil)
			}
			if action != "" && (action != "start" || !recordingActive) {
				// A general wakeword can be the first partial of a named
				// invocation. Give the recognizer time to hear the name.
				if action == "start" && invoked == "" && invocation != "" && voiceWords(event.Text) == invocation {
					targetDeadline = time.Now().Add(2 * time.Second)
				} else {
					if err := wire.Reset(listen); err != nil {
						return err
					}
					for len(results) > 0 {
						<-results
					}
				}
				report("trigger-"+action, invoked, nil)
				switch action {
				case "start":
					recordingActive, target = true, invoked
					sequence++
					recording = append(recording[:0], pre...)
				case "delete":
					recordingActive, recording, pre = false, nil, nil
					flush("delete")
				case "stop":
					recordingActive, pre = false, nil
					flush("append")
				case "send":
					recordingActive, pre = false, nil
					flush("submit")
				}
			}
		default:
		}
		energy := voiceEnergy(frame)
		updateMicLevel(level, energy)
		if testing {
			peak, signalBytes = max(peak, energy), signalBytes+len(frame)
			if signalBytes >= 2*pcmSecond {
				report("signal", fmt.Sprintf("%.4f", peak), nil)
				signalBytes, peak = 0, 0
			}
		}
		if recordingActive {
			if energy >= micVAD(gs, "energy") {
				quiet = 0
			} else {
				quiet += len(frame)
			}
			if len(recording) > 0 || quiet == 0 {
				recording = append(recording, frame...)
			}
			if len(recording) >= 12*pcmSecond || len(recording) > 0 && quiet >= max(3200, silence) {
				flush("append")
			}
		}
		pre = append(pre, frame...)
		if len(pre) > preBytes {
			pre = pre[len(pre)-preBytes:]
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	select {
	case streamErr := <-readError:
		if err == nil || errors.Is(err, context.Canceled) {
			err = streamErr
		}
	default:
	}
	return err
}

func voiceEnergy(frame []byte) float64 {
	var squares float64
	for i := 0; i+1 < len(frame); i += 2 {
		n := float64(int16(binary.LittleEndian.Uint16(frame[i:]))) / 32768
		squares += n * n
	}
	return math.Sqrt(squares / float64(len(frame)/2))
}

const (
	micLevelWindow = 20 // Two seconds of 100 ms RMS samples.
	micLevelStale  = 450 * time.Millisecond
)

type micMeter struct {
	mu          sync.Mutex
	levels      [micLevelWindow]float64
	next, count int
	last        time.Time
}

func updateMicLevel(meter *micMeter, rms float64) {
	// Keep the quiet-room floor so near-silent input does not animate.
	db := max(-58, 20*math.Log10(max(rms, 0.000001)))
	meter.mu.Lock()
	defer meter.mu.Unlock()
	now := time.Now()
	if now.Sub(meter.last) > micLevelStale {
		meter.next, meter.count = 0, 0
	}
	meter.levels[meter.next] = db
	meter.next = (meter.next + 1) % len(meter.levels)
	meter.count = min(meter.count+1, len(meter.levels))
	meter.last = now
}

func (meter *micMeter) glyphs(now time.Time) string {
	meter.mu.Lock()
	defer meter.mu.Unlock()
	if meter.count == 0 || now.Sub(meter.last) > micLevelStale {
		return "·····"
	}
	low, high := meter.levels[0], meter.levels[0]
	for _, db := range meter.levels[1:meter.count] {
		low, high = min(low, db), max(high, db)
	}
	if low == high {
		return "·····"
	}
	heights := []rune("·▁▂▃▄▅▆▇█")
	samples := [5]rune{'·', '·', '·', '·', '·'}
	for i := 1; i <= min(len(samples), meter.count); i++ {
		db := meter.levels[(meter.next+len(meter.levels)-i)%len(meter.levels)]
		level := int(math.Round((db - low) / (high - low) * float64(len(heights)-1)))
		samples[len(samples)-i] = heights[level]
	}
	return string(samples[:])
}

func voiceWords(text string) string {
	words := strings.FieldsFunc(strings.ToUpper(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	return strings.Join(words, " ")
}

func trimVoiceTrigger(gs config.GlobalSettings, text string) string {
	words := strings.Fields(text)
	for _, action := range []string{"start", "stop", "send", "delete"} {
		for _, phrase := range strings.Split(micTrigger(gs, action), ",") {
			normalized := voiceWords(phrase)
			n := len(strings.Fields(normalized))
			if n == 0 || len(words) < n {
				continue
			}
			if action == "start" && voiceWords(strings.Join(words[:n], " ")) == normalized {
				words = words[n:]
			} else if action != "start" && voiceWords(strings.Join(words[len(words)-n:], " ")) == normalized {
				words = words[:len(words)-n]
			}
		}
	}
	return strings.Join(words, " ")
}

func trimLeadingVoicePhrase(text, phrase string) string {
	phrase = voiceWords(phrase)
	fields := strings.Fields(text)
	n := len(strings.Fields(phrase))
	if n > 0 && n <= len(fields) && voiceWords(strings.Join(fields[:n], " ")) == phrase {
		return strings.Join(fields[n:], " ")
	}
	return text
}

func (m *Model) finishMicEvent(event micEvent) tea.Cmd {
	if event.generation != m.mic.generation {
		return nil
	}
	direct := strings.HasPrefix(event.action, "direct-")
	action := strings.TrimPrefix(event.action, "direct-")
	if direct || action == "ended" {
		m.stopMic()
		m.syncLayout()
	}
	if event.err != nil {
		if action == "ended" {
			m.mic.paused = true
		}
		return m.finishVoiceOutput(voiceOutputMsg{err: event.err})
	}
	if action == "ready" {
		m.mic.phase = "hotword"
		m.syncLayout()
		return nil
	}
	if action == "stt-start" || action == "stt-end" {
		m.mic.transcribing = action == "stt-start"
		if m.mic.transcribing {
			m.sttSpinner = 0
		}
		m.syncLayout()
		return nil
	}
	switch action {
	case "trigger-start":
		m.mic.dictating = true
	case "trigger-stop", "trigger-send", "trigger-delete":
		m.mic.dictating = false
	}
	if m.micTest {
		var label string
		switch action {
		case "signal":
			label = uiText("voice_mictest_signal")
		case "partial":
			label = uiText("voice_mictest_partial")
		case "trigger-start":
			label = uiText("voice_mictest_start")
		case "trigger-stop":
			label = uiText("voice_mictest_stop")
		case "trigger-send":
			label = uiText("voice_mictest_send")
		case "delete":
			label = uiText("voice_mictest_delete")
		case "append":
			label = uiText("voice_mictest_append")
		case "submit":
			label = uiText("voice_mictest_submit")
		}
		if label != "" {
			m.appendLog(uiText("voice_mictest_title"), strings.TrimSpace(label+" "+event.text))
		}
		m.syncLayout()
	} else if m.mode == modeChat && m.overlay == overlayNone {
		switch action {
		case "delete":
			if m.lastVoiceText != "" && strings.HasSuffix(m.activeInputValue(), m.lastVoiceText) {
				m.setActiveInputValue(strings.TrimSuffix(m.activeInputValue(), m.lastVoiceText))
				m.lastVoiceText = ""
				m.refreshPromptAndSuggestions()
			}
		case "append", "submit":
			if text := strings.TrimSpace(event.text); text != "" {
				before := m.activeInputValue()
				if strings.HasPrefix(strings.TrimSpace(before), "/") {
					m.appendLog(uiText("voice"), text)
					m.syncLayout()
					return nil
				}
				after := strings.TrimSpace(before + " " + text)
				m.setActiveInputValue(after)
				m.lastVoiceText = text
				if strings.HasPrefix(after, before) {
					m.lastVoiceText = strings.TrimPrefix(after, before)
				}
				m.refreshPromptAndSuggestions()
			}
			if action == "submit" && (!direct || strings.TrimSpace(event.text) != "") {
				prompt := m.activeInputValue()
				// Dictation never dispatches slash commands or changes permission mode.
				if strings.TrimSpace(prompt) != "" && !strings.HasPrefix(strings.TrimSpace(prompt), "/") {
					m.setActiveInputValue("")
					cmd, _ := m.handleSubmit(prompt)
					return cmd
				}
			}
		}
		m.syncLayout()
	}
	return nil
}

func (m *Model) voiceStatus() string {
	if iphoneMode.Load() {
		return ""
	}
	var icons string
	settings := config.LoadGlobalSettings()
	if agentVoiceEnabled(m.orch.ActiveAgent(), settings) {
		icons = " 🔈"
	}
	if (m.voice.cancel != nil && !m.voice.waiting) || m.voicePreview {
		icons = " 🔊"
	}
	return icons + m.microphoneStatus(m.hotwordEnabled(settings))
}

func (m *Model) microphoneStatus(hotword bool) string {
	var icon string
	color := m.sty.Palette.Info
	switch m.mic.phase {
	case "hold", "transcribing":
		icon = "🎤"
		color = m.sty.Palette.Success
	case "hotword":
		icon = "🎙️"
		if m.mic.dictating {
			color = m.sty.Palette.Success
		}
	default:
		if hotword {
			icon = "🎙️…"
			if m.hotwordMuted || m.mic.paused {
				icon = "🎙️×"
				color = m.sty.Palette.FgMoreSubtle
			}
		}
	}
	var status string
	if icon != "" {
		style := lipgloss.NewStyle().Foreground(lipgloss.Color(color))
		status = " " + style.Render(icon)
		if m.mic.level != nil && (m.mic.phase == "hold" || m.mic.phase == "hotword") {
			status += " " + style.Render(m.mic.level.glyphs(time.Now()))
		}
	}
	if m.mic.transcribing {
		style := lipgloss.NewStyle().Foreground(lipgloss.Color(m.sty.Palette.Info))
		status += " " + style.Render(brailleFrames[m.sttSpinner])
	}
	return status
}
