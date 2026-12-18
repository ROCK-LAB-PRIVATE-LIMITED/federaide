package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduleSaveIdentifiesInvalidField(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("workspace fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	k := &Keystore{fallbackPath: filepath.Join(dir, "keystore.enc.json")}
	for _, tc := range []struct {
		name, field string
		modify      func(*Schedule)
	}{
		{"missing agent", "agent", func(s *Schedule) { s.Agent = "" }},
		{"blank task prompt", "prompt", func(s *Schedule) { s.Prompt = " \n " }},
		{"relative workspace", "folder", func(s *Schedule) { s.Workspace = "relative" }},
		{"file as workspace", "folder", func(s *Schedule) { s.Workspace = file }},
		{"missing workspace", "folder_access", func(s *Schedule) { s.Workspace = filepath.Join(dir, "missing") }},
		{"invalid date", "date", func(s *Schedule) { s.Date = "2026-02-29" }},
		{"invalid time", "time", func(s *Schedule) { s.Time = "24:00" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Schedule{ID: "job", Agent: "Rita", Prompt: "Check notes", Workspace: dir,
				Date: "2026-12-18", Time: "09:00", Repeat: "daily", Tools: []string{}}
			tc.modify(&s)
			err := k.SaveSchedule(dir, "password", s)
			var fieldErr *ScheduleFieldError
			if !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("got %v, want a validation error for %s", err, tc.field)
			}
		})
	}
}

func TestScheduleStatePermissionsArePartOfApprovedDefinition(t *testing.T) {
	schedule := Schedule{Tools: []string{}}
	for _, state := range []BackgroundStatePermissions{{Memory: true}, {Affect: true}, {Memory: true, Affect: true}} {
		updated := schedule
		updated.State = state
		if updated.SameDefinition(schedule) {
			t.Fatalf("state change %+v did not change the approved definition", state)
		}
	}
}

func TestOneTimeScheduleExpiresOnlyAfterConsumption(t *testing.T) {
	dir := t.TempDir()
	k := &Keystore{fallbackPath: filepath.Join(dir, "keystore.enc.json")}
	if err := k.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	s := Schedule{ID: "once", Agent: "Rita", Prompt: "Check notes", Workspace: dir,
		Date: "2026-12-18", Time: "09:15", Repeat: "once", Active: true, Tools: []string{}}
	if err := k.SaveSchedule(dir, "password", s); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 9, 15, 0, 0, time.UTC)
	due, err := k.DueSchedules(dir, now)
	if err != nil || len(due) != 1 {
		t.Fatalf("could not load one-time schedule: %v", err)
	}
	occurrence := due[0]
	if ok, err := k.HandleScheduleOccurrence(dir, occurrence, now, true); err != nil || !ok {
		t.Fatalf("could not snooze one-time schedule: %v", err)
	}
	if err := k.CompleteOneTimeSchedule(dir, occurrence); err != nil {
		t.Fatal(err)
	}
	now = now.Add(15 * time.Minute)
	if ok, err := k.HandleScheduleOccurrence(dir, occurrence, now, false); err != nil || !ok {
		t.Fatalf("could not claim snoozed one-time schedule: %v", err)
	}
	saved, err := k.Schedules(dir)
	if err != nil || !saved[s.ID].SameDefinition(occurrence.Schedule) {
		t.Fatalf("grant disappeared while the one-time job could still be running: %v", err)
	}
	if later, err := k.DueSchedules(dir, now.Add(48*time.Hour)); err != nil || len(later) != 0 {
		t.Fatalf("consumed one-time job became due again: %v, %v", later, err)
	}
	if err := k.CompleteOneTimeSchedule(dir, occurrence); err != nil {
		t.Fatal(err)
	}
	if saved, err := k.Schedules(dir); err != nil || len(saved) != 0 {
		t.Fatalf("completed one-time job remained in the keyring: %v, %v", saved, err)
	}
}

func TestScheduleRecurrence(t *testing.T) {
	parse := func(value string) time.Time {
		t.Helper()
		date, err := time.Parse("2006-01-02 15:04", value)
		if err != nil {
			t.Fatal(err)
		}
		return date
	}
	for _, tt := range []struct {
		repeat, start, now, want string
	}{
		{"once", "2024-01-01", "2024-01-01 08:59", ""},
		{"once", "2024-01-01", "2024-01-05 09:00", "2024-01-01 09:00"},
		{"hourly", "2024-01-01", "2024-01-01 08:59", ""},
		{"hourly", "2024-01-01", "2024-01-01 10:59", "2024-01-01 10:00"},
		{"hourly", "2024-01-01", "2024-01-02 00:00", "2024-01-02 00:00"},
		{"daily", "2024-01-01", "2024-01-01 08:59", ""},
		{"daily", "2024-01-01", "2024-01-04 08:59", "2024-01-03 09:00"},
		{"weekly", "2024-01-01", "2024-01-15 08:59", "2024-01-08 09:00"},
		{"monthly", "2024-01-31", "2024-02-29 09:00", "2024-02-29 09:00"},
		{"monthly", "2024-01-31", "2024-03-31 09:00", "2024-03-31 09:00"},
		{"annually", "2024-02-29", "2025-03-01 09:00", "2025-02-28 09:00"},
	} {
		t.Run(tt.repeat+"/"+tt.now, func(t *testing.T) {
			s := Schedule{Date: tt.start, Time: "09:00", Repeat: tt.repeat}
			got, due := s.LastOccurrence(parse(tt.now))
			if tt.want == "" {
				if due {
					t.Fatalf("unexpected occurrence %v", got)
				}
			} else if !due || !got.Equal(parse(tt.want)) {
				t.Fatalf("got %v, due=%v, want %s", got, due, tt.want)
			}
		})
	}
}

func TestOverdueScheduleOccurrenceCanRunBeforeItsSuccessor(t *testing.T) {
	dir := t.TempDir()
	k := &Keystore{fallbackPath: filepath.Join(dir, "keystore.enc.json")}
	if err := k.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	s := Schedule{ID: "job", Agent: "Rita", Prompt: "Check notes", Workspace: dir,
		Date: "2026-12-18", Time: "09:15", Repeat: "hourly", Active: true, Tools: []string{}}
	if err := k.SaveSchedule(dir, "password", s); err != nil {
		t.Fatal(err)
	}
	saved, err := k.Schedules(dir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 18, 9, 15, 0, 0, time.UTC)
	now := start.Add(2*time.Hour + time.Minute)
	for _, offset := range []time.Duration{0, time.Hour, 2 * time.Hour} {
		occurrence := ScheduleOccurrence{Schedule: saved[s.ID], DueAt: start.Add(offset)}
		if ok, err := k.ScheduleOccurrencePending(dir, occurrence, now); err != nil || !ok {
			t.Fatalf("queued occurrence at %v is no longer pending: %v", occurrence.DueAt, err)
		}
		if ok, err := k.HandleScheduleOccurrence(dir, occurrence, now, false); err != nil || !ok {
			t.Fatalf("could not handle queued occurrence at %v: %v", occurrence.DueAt, err)
		}
		if ok, err := k.ScheduleOccurrencePending(dir, occurrence, now); err != nil || ok {
			t.Fatalf("handled occurrence at %v is still pending: %v", occurrence.DueAt, err)
		}
	}
	for _, invalid := range []time.Time{now, start.Add(3 * time.Hour)} {
		if ok, err := k.ScheduleOccurrencePending(dir, ScheduleOccurrence{saved[s.ID], invalid}, now); err != nil || ok {
			t.Fatalf("accepted an invalid due time %v: %v", invalid, err)
		}
	}
}

func TestSchedulesRequirePasswordForEachChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc.json")
	keys := &Keystore{fallbackPath: path}
	if err := keys.Unlock("passphrase"); err != nil {
		t.Fatal(err)
	}
	s := Schedule{
		ID: "fixture", Agent: "Rita", Prompt: "private scheduled prompt",
		Workspace: dir, Date: "2024-01-01", Time: "09:00",
		Repeat: "daily", Active: true, Tools: []string{"search_web"},
	}
	if err := keys.SaveSchedule(dir, "", s); err == nil {
		t.Fatal("unlocked keyring accepted a save without a password")
	}
	if err := keys.SaveSchedule(dir, "passphrase", s); err != nil {
		t.Fatal(err)
	}
	if err := keys.DeleteSchedule(dir, "wrong", s.ID); !errors.Is(err, ErrInvalidMasterPassword) {
		t.Fatalf("wrong password should return a retryable authorization error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(s.Prompt)) || bytes.Contains(data, []byte(s.Tools[0])) {
		t.Fatal("schedule or grants are readable outside the encrypted keyring")
	}
	instance := &Keystore{fallbackPath: path}
	if _, err := instance.Schedules(dir); err != ErrKeystoreLocked {
		t.Fatalf("locked read returned %v", err)
	}
	if err := instance.Unlock("passphrase"); err != nil {
		t.Fatal(err)
	}
	got, err := instance.Schedules(dir)
	if err != nil || got[s.ID].Prompt != s.Prompt {
		t.Fatalf("reopening did not recover the schedule: %v", err)
	}
	now := time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC)
	due, err := instance.DueSchedules(dir, now)
	if err != nil || len(due) != 1 {
		t.Fatalf("expected one due schedule: %v", err)
	}
	if handled, err := instance.HandleScheduleOccurrence(dir, due[0], now, true); err != nil || !handled {
		t.Fatalf("snooze failed: %v", err)
	}
	if pending, err := keys.DueSchedules(dir, now.Add(14*time.Minute)); err != nil || len(pending) != 0 {
		t.Fatalf("snoozed schedule was due before 15 minutes: %v", err)
	}
	now = now.Add(15 * time.Minute)
	edited := s
	edited.Tools = []string{}
	if err := instance.SaveSchedule(dir, "passphrase", edited); err != nil {
		t.Fatal(err)
	}
	if handled, err := keys.HandleScheduleOccurrence(dir, due[0], now, false); err != nil || handled {
		t.Fatalf("stale tool grant could start an edited schedule: %v", err)
	}
	due, err = keys.DueSchedules(dir, now)
	if err != nil || len(due) != 1 || len(due[0].Schedule.Tools) != 0 {
		t.Fatalf("updated grant was not used: %v", err)
	}
	if handled, err := keys.HandleScheduleOccurrence(dir, due[0], now, false); err != nil || !handled {
		t.Fatalf("claim failed after snooze: %v", err)
	}
	if handled, err := instance.HandleScheduleOccurrence(dir, due[0], now, false); err != nil || handled {
		t.Fatalf("the same occurrence could be claimed again: %v", err)
	}
	got, err = instance.Schedules(t.TempDir())
	if err != nil || len(got) != 0 {
		t.Fatalf("another team could see the schedule: %v", err)
	}
	if err := instance.DeleteSchedule(dir, "passphrase", s.ID); err != nil {
		t.Fatal(err)
	}
	got, err = keys.Schedules(dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("deletion was not observed by the original instance: %v", err)
	}
}
