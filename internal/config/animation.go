package config

const MaxAnimationMillis = 1<<31 - 1
const DefaultComposerPauseMillis = 5000

const (
	DefaultFlourishDurationMS = 900
	DefaultFlourishStartSpeed = 160
	DefaultFlourishEndSpeed   = 40
	MaxFlourishSpeed          = 1000
)

const (
	ShortcutScrollRightToLeft = "right_to_left"
	ShortcutScrollLeftToRight = "left_to_right"
	FlourishCurveLogarithmic  = "logarithmic"
	FlourishCurveLinear       = "linear"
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
	FlourishPauseMS    int    `json:"flourish_pause_ms"`
	FlourishStartSpeed int    `json:"flourish_start_speed"`
	FlourishEndSpeed   int    `json:"flourish_end_speed"`
	FlourishCurve      string `json:"flourish_curve"`
}

func defaultAnimationSettings() AnimationSettings {
	return AnimationSettings{StartDelayMS: 1000, StepMS: 300, IPhoneStepMS: 450, RepeatDelayMS: 5000, ComposerPauseMS: DefaultComposerPauseMillis, ShortcutDirection: ShortcutScrollRightToLeft,
		FlourishDurationMS: DefaultFlourishDurationMS, FlourishCurve: FlourishCurveLogarithmic,
		FlourishStartSpeed: DefaultFlourishStartSpeed, FlourishEndSpeed: DefaultFlourishEndSpeed}
}

func (a *AnimationSettings) normalize() {
	defaults := defaultAnimationSettings()
	a.FlourishDurationMS, a.FlourishPauseMS = a.Flourish()
	if a.FlourishCurve != FlourishCurveLinear {
		a.FlourishCurve = FlourishCurveLogarithmic
	}
	a.FlourishStartSpeed, a.FlourishEndSpeed = a.FlourishSpeeds()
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

// Flourish returns the sweep duration and the gap between agent sweeps.
func (a AnimationSettings) Flourish() (durationMS, pauseMS int) {
	durationMS, pauseMS = a.FlourishDurationMS, a.FlourishPauseMS
	if durationMS < 1 || durationMS > MaxAnimationMillis {
		durationMS = DefaultFlourishDurationMS
	}
	return durationMS, min(max(pauseMS, 0), MaxAnimationMillis)
}

// FlourishSpeeds returns the relative start and end speeds within a sweep.
func (a AnimationSettings) FlourishSpeeds() (start, end int) {
	start, end = a.FlourishStartSpeed, a.FlourishEndSpeed
	if start < 1 || start > MaxFlourishSpeed {
		start = DefaultFlourishStartSpeed
	}
	if end < 1 || end > MaxFlourishSpeed {
		end = DefaultFlourishEndSpeed
	}
	return start, end
}
