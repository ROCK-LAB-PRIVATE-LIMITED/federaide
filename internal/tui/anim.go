/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package tui

import (
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"
)

const (
	animFPS           = 12
	iphoneAnimFPS     = 10
	animEllipsisSpeed = 5
)

var (
	animPlainMode     atomic.Bool
	AnimFrameInterval = time.Second / animFPS
	brailleFrames     = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	animEllipsis      = []string{"", ".", "..", "..."}
)

type AnimSettings struct {
	ID          string
	Size        int
	Label       string
	LabelColor  string
	GradColorA  string
	GradColorB  string
	CycleColors bool
	NoScramble  bool
	Suffix      func() string
	SuffixColor string
}

type Anim struct {
	settings     AnimSettings
	step         atomic.Int64
	ellipsisStep atomic.Int64
	suffix       func() string
}

func NewAnim(opts AnimSettings) *Anim {
	if opts.GradColorA == "" {
		opts.GradColorA = "#6B50FF"
	}
	if opts.GradColorB == "" {
		opts.GradColorB = "#FF60FF"
	}
	if opts.LabelColor == "" {
		opts.LabelColor = "#F1EFEF"
	}
	if opts.SuffixColor == "" {
		opts.SuffixColor = opts.LabelColor
	}
	return &Anim{
		settings: opts,
		suffix:   opts.Suffix,
	}
}

func (a *Anim) SetLabel(newLabel string) {
	a.settings.Label = newLabel
}

func (a *Anim) SetColors(labelColor, gradA, gradB, suffixColor string) {
	if labelColor != "" {
		a.settings.LabelColor = labelColor
	}
	if gradA != "" {
		a.settings.GradColorA = gradA
	}
	if gradB != "" {
		a.settings.GradColorB = gradB
	}
	if suffixColor != "" {
		a.settings.SuffixColor = suffixColor
	} else {
		a.settings.SuffixColor = a.settings.LabelColor
	}
}

func (a *Anim) Advance() bool {
	s := a.step.Add(1)
	if int(s) >= len(brailleFrames)*2 {
		a.step.Store(0)
	}
	es := a.ellipsisStep.Add(1)
	if int(es) >= animEllipsisSpeed*len(animEllipsis) {
		a.ellipsisStep.Store(0)
	}
	return true
}

func (a *Anim) Render() string {
	step := int(a.step.Load())
	glyph := brailleFrames[step%len(brailleFrames)]
	if animPlainMode.Load() {
		suffixStr := ""
		if a.suffix != nil {
			suffixStr = a.suffix()
		}
		if suffixStr != "" {
			return "\x1b[36m" + glyph + "\x1b[0m " + a.settings.Label + "  \x1b[2m" + suffixStr + "\x1b[0m"
		}
		if a.settings.Label != "" {
			es := (int(a.ellipsisStep.Load()) / animEllipsisSpeed) % len(animEllipsis)
			return "\x1b[36m" + glyph + "\x1b[0m " + a.settings.Label + animEllipsis[es]
		}
		return "\x1b[36m" + glyph + "\x1b[0m"
	}

	// Smooth back-and-forth color pulse between GradColorA and GradColorB
	phase := float64(step%len(brailleFrames)) / float64(len(brailleFrames)-1)
	if (step/len(brailleFrames))%2 == 1 {
		phase = 1.0 - phase
	}
	spinColor := BlendHex(a.settings.GradColorA, a.settings.GradColorB, phase)

	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(spinColor)).Bold(true).Render(glyph))

	if a.settings.Label != "" {
		b.WriteByte(' ')
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(a.settings.LabelColor)).Render(a.settings.Label))
	}

	suffixStr := ""
	if a.suffix != nil {
		suffixStr = a.suffix()
	}

	if suffixStr != "" {
		b.WriteString("  ")
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(a.settings.SuffixColor)).Render(suffixStr))
	} else if a.settings.Label != "" {
		es := (int(a.ellipsisStep.Load()) / animEllipsisSpeed) % len(animEllipsis)
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(a.settings.LabelColor)).Render(animEllipsis[es]))
	}

	return b.String()
}
