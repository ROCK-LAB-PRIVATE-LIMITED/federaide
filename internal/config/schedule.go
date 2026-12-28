package config

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Schedule is the user-approved definition. Due times use the runner's local timezone.
type Schedule struct {
	ID               string                       `json:"id"`
	Agent            string                       `json:"agent_name"`
	Prompt           string                       `json:"prompt"`
	Workspace        string                       `json:"workspace"`
	Date             string                       `json:"date_str"`
	Time             string                       `json:"time_str"`
	Repeat           string                       `json:"repeat"`
	Active           bool                         `json:"is_active"`
	Automatic        bool                         `json:"automatic"`
	Tools            []string                     `json:"tools"`
	ContractorResume *ContractorResume            `json:"contractor_resume,omitempty"`
	ExternalTools    map[string]ScheduleToolGrant `json:"external_tools,omitempty"`
	State            BackgroundStatePermissions   `json:"state,omitzero"`
}

// ScheduleToolGrant binds an external tool to its reviewed identity and exact
// JSON arguments. The model supplies neither at execution time.
type ScheduleToolGrant struct {
	Fingerprint string `json:"fingerprint"`
	Arguments   string `json:"arguments"`
}

// ScheduleFieldError identifies the field a user must correct before saving.
type ScheduleFieldError struct {
	Field string
	Err   error
}

func (e *ScheduleFieldError) Error() string { return e.Err.Error() }
func (e *ScheduleFieldError) Unwrap() error { return e.Err }

func (s Schedule) SameDefinition(other Schedule) bool {
	resumeMatches := (s.ContractorResume == nil && other.ContractorResume == nil) ||
		(s.ContractorResume != nil && other.ContractorResume != nil && *s.ContractorResume == *other.ContractorResume)
	return resumeMatches && s.ID == other.ID && s.Agent == other.Agent && s.Prompt == other.Prompt &&
		s.Workspace == other.Workspace && s.Date == other.Date && s.Time == other.Time &&
		s.Repeat == other.Repeat && s.Active == other.Active && s.Automatic == other.Automatic &&
		s.State == other.State && slices.Equal(s.Tools, other.Tools) && maps.Equal(s.ExternalTools, other.ExternalTools)
}

// ScheduleOccurrence is a due job and the time that identifies its run.
type ScheduleOccurrence struct {
	Schedule Schedule
	DueAt    time.Time
}

type scheduleProgress struct {
	HandledAt time.Time `json:"handled_at,omitempty"`
	SnoozedTo time.Time `json:"snoozed_to,omitempty"`
}

// LastOccurrence returns the most recent scheduled time. Hourly repeats use
// elapsed hours from the local start time. Monthly
// and annual recurrences clamp to the last day of a short month and recover
// the original day when the calendar permits it again.
func (s Schedule) LastOccurrence(now time.Time) (time.Time, bool) {
	anchor, err := time.ParseInLocation("2006-01-02 15:04", s.Date+" "+s.Time, now.Location())
	if err != nil || anchor.After(now) {
		return time.Time{}, false
	}
	var candidate time.Time
	switch s.Repeat {
	case "once":
		candidate = anchor
	case "hourly":
		seconds := now.Unix() - anchor.Unix()
		candidate = time.Unix(anchor.Unix()+seconds/3600*3600, 0).In(now.Location())
	case "daily", "weekly":
		step := 1
		if s.Repeat == "weekly" {
			step = 7
		}
		startDay := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, time.UTC)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		days := (today.Unix() - startDay.Unix()) / 86400
		offset := int(days) / step * step
		candidate = anchor.AddDate(0, 0, offset)
		if candidate.After(now) {
			candidate = anchor.AddDate(0, 0, offset-step)
		}
	case "monthly":
		candidate = s.occurrenceInMonth(anchor, now.Year(), now.Month())
		if candidate.After(now) {
			candidate = s.occurrenceInMonth(anchor, now.Year(), now.Month()-1)
		}
	case "annually":
		candidate = s.occurrenceInMonth(anchor, now.Year(), anchor.Month())
		if candidate.After(now) {
			candidate = s.occurrenceInMonth(anchor, now.Year()-1, anchor.Month())
		}
	default:
		return time.Time{}, false
	}
	return candidate, !candidate.Before(anchor)
}

func (s Schedule) occurrenceInMonth(anchor time.Time, year int, month time.Month) time.Time {
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, anchor.Location()).Day()
	return time.Date(year, month, min(anchor.Day(), lastDay), anchor.Hour(), anchor.Minute(), 0, 0, anchor.Location())
}

func ScheduleRepeatOptions() []string {
	return []string{"once", "hourly", "daily", "weekly", "monthly", "annually"}
}

func (s Schedule) validate() error {
	switch {
	case s.ID == "":
		return errors.New("missing job ID")
	case strings.TrimSpace(s.Agent) == "":
		return &ScheduleFieldError{Field: "agent", Err: errors.New("missing agent")}
	case strings.TrimSpace(s.Prompt) == "":
		return &ScheduleFieldError{Field: "prompt", Err: errors.New("missing task prompt")}
	case !filepath.IsAbs(s.Workspace):
		return &ScheduleFieldError{Field: "folder", Err: errors.New("workspace must be an absolute path")}
	}
	if _, err := time.Parse("2006-01-02", s.Date); err != nil {
		return &ScheduleFieldError{Field: "date", Err: err}
	}
	if _, err := time.Parse("15:04", s.Time); err != nil {
		return &ScheduleFieldError{Field: "time", Err: err}
	}
	if !slices.Contains(ScheduleRepeatOptions(), s.Repeat) {
		return errors.New("invalid schedule recurrence")
	}
	if s.Tools == nil {
		return errors.New("schedule requires an explicit tool selection")
	}
	if resume := s.ContractorResume; resume != nil {
		if s.Repeat != "once" || !validThreadReference(resume.Reference) || resume.Tool == "" ||
			len(s.Tools) != 0 || len(s.ExternalTools) != 0 {
			return &ScheduleFieldError{Field: "contractor_resume", Err: errors.New("invalid contractor resume schedule")}
		}
	}
	seen := make(map[string]bool, len(s.Tools))
	for _, tool := range s.Tools {
		if tool == "" || seen[tool] {
			return errors.New("invalid or duplicate scheduled tool")
		}
		seen[tool] = true
	}
	for name, grant := range s.ExternalTools {
		var object map[string]json.RawMessage
		if !seen[name] || len(grant.Fingerprint) != 64 || len(grant.Arguments) > 8192 ||
			json.Unmarshal([]byte(grant.Arguments), &object) != nil || object == nil {
			return errors.New("invalid scheduled external tool grant")
		}
	}
	return nil
}

func scheduleKey(teamDir string) string {
	return "schedules:" + TeamStorageDir(filepath.Clean(ExpandPath(teamDir)))
}

func scheduleProgressKey(teamDir string) string {
	return "schedule_progress:" + TeamStorageDir(filepath.Clean(ExpandPath(teamDir)))
}

func decodeScheduleProgress(entries map[string]json.RawMessage, key string) (map[string]scheduleProgress, error) {
	progress := make(map[string]scheduleProgress)
	if raw, ok := entries[key]; ok {
		if err := json.Unmarshal(raw, &progress); err != nil || progress == nil {
			return nil, errors.New("invalid keyring schedule progress")
		}
	}
	return progress, nil
}

// DueSchedules finds pending occurrences without advancing scheduler state.
func (k *Keystore) DueSchedules(teamDir string, now time.Time) ([]ScheduleOccurrence, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return nil, err
	}
	defer wipeSecretValues(entries)
	schedules, err := decodeSchedules(entries, scheduleKey(teamDir))
	if err != nil {
		return nil, err
	}
	progress, err := decodeScheduleProgress(entries, scheduleProgressKey(teamDir))
	if err != nil {
		return nil, err
	}
	var due []ScheduleOccurrence
	for id, schedule := range schedules {
		last, valid := schedule.LastOccurrence(now)
		if schedule.Active && valid && last.After(progress[id].HandledAt) && !progress[id].SnoozedTo.After(now) {
			due = append(due, ScheduleOccurrence{Schedule: schedule, DueAt: last})
		}
	}
	slices.SortFunc(due, func(a, b ScheduleOccurrence) int {
		if order := a.DueAt.Compare(b.DueAt); order != 0 {
			return order
		}
		return strings.Compare(a.Schedule.ID, b.Schedule.ID)
	})
	return due, nil
}

// ScheduleOccurrencePending checks a queued occurrence before asking for approval.
func (k *Keystore) ScheduleOccurrencePending(teamDir string, occurrence ScheduleOccurrence, now time.Time) (bool, error) {
	return k.scheduleOccurrence(teamDir, occurrence, now, false, false)
}

// HandleScheduleOccurrence records Run now, Skip, or Snooze without changing
// user-approved tools or job settings.
func (k *Keystore) HandleScheduleOccurrence(teamDir string, occurrence ScheduleOccurrence, now time.Time, snooze bool) (bool, error) {
	return k.scheduleOccurrence(teamDir, occurrence, now, true, snooze)
}

// CompleteOneTimeSchedule expires a consumed job after its tools have finished
// using the approved definition. A snoozed job or an edited definition stays.
func (k *Keystore) CompleteOneTimeSchedule(teamDir string, occurrence ScheduleOccurrence) error {
	if occurrence.Schedule.Repeat != "once" {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return err
	}
	defer wipeSecretValues(entries)
	key, progressKey := scheduleKey(teamDir), scheduleProgressKey(teamDir)
	schedules, err := decodeSchedules(entries, key)
	if err != nil {
		return err
	}
	id := occurrence.Schedule.ID
	saved, ok := schedules[id]
	if !ok || !saved.SameDefinition(occurrence.Schedule) {
		return nil
	}
	progress, err := decodeScheduleProgress(entries, progressKey)
	if err != nil || !progress[id].HandledAt.Equal(occurrence.DueAt) {
		return err
	}
	delete(schedules, id)
	delete(progress, id)
	for name, value := range map[string]any{key: schedules, progressKey: progress} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		clear(entries[name])
		entries[name] = encoded
	}
	return k.writeFallbackMapLocked(entries, k.masterPass)
}

func (k *Keystore) scheduleOccurrence(teamDir string, occurrence ScheduleOccurrence, now time.Time, record, snooze bool) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return false, err
	}
	defer wipeSecretValues(entries)
	schedules, err := decodeSchedules(entries, scheduleKey(teamDir))
	if err != nil {
		return false, err
	}
	id := occurrence.Schedule.ID
	current, exists := schedules[id]
	snapshot := occurrence.Schedule
	dueAt := occurrence.DueAt.In(now.Location())
	if !exists || !current.Active || dueAt.After(now) || !current.SameDefinition(snapshot) {
		return false, nil
	}
	if expected, valid := current.LastOccurrence(dueAt); !valid || !expected.Equal(dueAt) {
		return false, nil
	}
	key := scheduleProgressKey(teamDir)
	progress, err := decodeScheduleProgress(entries, key)
	if err != nil {
		return false, err
	}
	previous := progress[id]
	if !dueAt.After(previous.HandledAt) || previous.SnoozedTo.After(now) {
		return false, nil
	}
	if !record {
		return true, nil
	}
	if snooze {
		previous.SnoozedTo = now.Add(15 * time.Minute)
	} else {
		previous = scheduleProgress{HandledAt: dueAt}
	}
	progress[id] = previous
	encoded, err := json.Marshal(progress)
	if err != nil {
		return false, err
	}
	clear(entries[key])
	entries[key] = encoded
	if err := k.writeFallbackMapLocked(entries, k.masterPass); err != nil {
		return false, err
	}
	return true, nil
}

func decodeSchedules(entries map[string]json.RawMessage, key string) (map[string]Schedule, error) {
	schedules := make(map[string]Schedule)
	if raw, ok := entries[key]; ok {
		if err := json.Unmarshal(raw, &schedules); err != nil || schedules == nil {
			return nil, errors.New("invalid keyring schedules")
		}
		for id, schedule := range schedules {
			if schedule.ID != id || schedule.validate() != nil {
				return nil, errors.New("invalid keyring schedule")
			}
		}
	}
	return schedules, nil
}

func (k *Keystore) scheduleEntriesLocked() (map[string]json.RawMessage, error) {
	if !k.unlocked {
		return nil, ErrKeystoreLocked
	}
	raw, err := os.ReadFile(k.fallbackPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k.fallbackCache, k.fallbackLoaded = raw, true
	return k.readFallbackMapLocked()
}

func (k *Keystore) Schedules(teamDir string) (map[string]Schedule, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return nil, err
	}
	defer wipeSecretValues(entries)
	return decodeSchedules(entries, scheduleKey(teamDir))
}

func (k *Keystore) SaveSchedule(teamDir, password string, schedule Schedule) error {
	if err := schedule.validate(); err != nil {
		return err
	}
	workspace, err := filepath.EvalSymlinks(schedule.Workspace)
	if err != nil {
		return &ScheduleFieldError{Field: "folder_access", Err: err}
	}
	info, err := os.Stat(workspace)
	if err != nil {
		return &ScheduleFieldError{Field: "folder_access", Err: err}
	}
	if !info.IsDir() {
		return &ScheduleFieldError{Field: "folder", Err: errors.New("schedule workspace is not a directory")}
	}
	schedule.Workspace = workspace
	if resume := schedule.ContractorResume; resume != nil {
		thread, err := k.ContractorThread(teamDir, schedule.Agent, resume.Reference)
		profile, ok := Contractor(resume.Tool)
		if err != nil || !ok || !thread.Matches(profile) || thread.Folder != workspace {
			return &ScheduleFieldError{Field: "contractor_resume", Err: errors.New("saved contractor thread or folder is unavailable")}
		}
	}
	return k.changeSchedules(teamDir, password, func(schedules map[string]Schedule) {
		schedules[schedule.ID] = schedule
	})
}

func (k *Keystore) DeleteSchedule(teamDir, password, id string) error {
	return k.changeSchedules(teamDir, password, func(schedules map[string]Schedule) {
		delete(schedules, id)
	})
}

func (k *Keystore) changeSchedules(teamDir, password string, change func(map[string]Schedule)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.unlocked {
		return ErrKeystoreLocked
	}
	if password == "" || subtle.ConstantTimeCompare([]byte(password), []byte(k.masterPass)) != 1 {
		return ErrInvalidMasterPassword
	}
	entries, err := k.scheduleEntriesLocked()
	if err != nil {
		return err
	}
	defer wipeSecretValues(entries)
	key := scheduleKey(teamDir)
	schedules, err := decodeSchedules(entries, key)
	if err != nil {
		return err
	}
	change(schedules)
	encoded, err := json.Marshal(schedules)
	if err != nil {
		return fmt.Errorf("encode schedules: %w", err)
	}
	clear(entries[key])
	entries[key] = encoded
	return k.writeFallbackMapLocked(entries, k.masterPass)
}
