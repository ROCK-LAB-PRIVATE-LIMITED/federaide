package config

const MaxAnimationMillis = 1<<31 - 1
const DefaultComposerPauseMillis = 5000

const (
	DefaultFlourishDurationMS = 900
	DefaultFlourishRepeats    = 3
	MaxFlourishRepeats        = 100
)

const (
	ShortcutScrollRightToLeft = "right_to_left"
	ShortcutScrollLeftToRight = "left_to_right"
)

// AnimationSettings controls text motion and timing in milliseconds.
type AnimationSettings struct {
	StartDelayMS       int    `json:"start_delay_ms"`
	StepMS             int    `json:"step_ms"`
	IPhoneStepMS       int    `json:"iphone_step_ms"`
	RepeatDelayMS      int    `json:"repeat_delay_ms"`
	ComposerPauseMS    int    `json:"composer_pause_ms"`
	ShortcutDirection  string `json:"shortcut_direction"`
	FlourishDurationMS int    `json:"flourish_duration_ms"`
	FlourishRepeats    int    `json:"flourish_repeats"`
	FlourishPauseMS    int    `json:"flourish_pause_ms"`
}

func defaultAnimationSettings() AnimationSettings {
	return AnimationSettings{StartDelayMS: 1000, StepMS: 300, IPhoneStepMS: 450, RepeatDelayMS: 5000, ComposerPauseMS: DefaultComposerPauseMillis, ShortcutDirection: ShortcutScrollRightToLeft,
		FlourishDurationMS: DefaultFlourishDurationMS, FlourishRepeats: DefaultFlourishRepeats}
}

func (a *AnimationSettings) normalize() {
	defaults := defaultAnimationSettings()
	a.FlourishDurationMS, a.FlourishPauseMS, a.FlourishRepeats = a.Flourish()
	if a.ShortcutDirection != ShortcutScrollLeftToRight {
		a.ShortcutDirection = ShortcutScrollRightToLeft
	}
	a.StartDelayMS = min(max(a.StartDelayMS, 0), MaxAnimationMillis)
	a.RepeatDelayMS = min(max(a.RepeatDelayMS, 0), MaxAnimationMillis)
	if a.StepMS < 1 || a.StepMS > MaxAnimationMillis {
		a.StepMS = defaults.StepMS
	}
	if a.IPhoneStepMS < 1 || a.IPhoneStepMS > MaxAnimationMillis {
		a.IPhoneStepMS = defaults.IPhoneStepMS
	}
	if a.ComposerPauseMS < 1 || a.ComposerPauseMS > MaxAnimationMillis {
		a.ComposerPauseMS = defaults.ComposerPauseMS
	}
}

// Flourish returns the per-sweep duration, inter-sweep pause and number of sweeps.
func (a AnimationSettings) Flourish() (durationMS, pauseMS, repeats int) {
	durationMS, pauseMS, repeats = a.FlourishDurationMS, a.FlourishPauseMS, a.FlourishRepeats
	if durationMS < 1 || durationMS > MaxAnimationMillis {
		durationMS = DefaultFlourishDurationMS
	}
	if repeats < 1 || repeats > MaxFlourishRepeats {
		repeats = DefaultFlourishRepeats
	}
	return durationMS, min(max(pauseMS, 0), MaxAnimationMillis), repeats
}
