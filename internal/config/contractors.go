package config

import (
	"slices"
	"strings"

	"github.com/rock-lab/fedlite/internal/contractor"
)

func Contractors() []contractor.Profile {
	var profiles []contractor.Profile
	for _, p := range LoadGlobalSettings().Contractors {
		if p.Validate() == nil && !slices.ContainsFunc(profiles, func(q contractor.Profile) bool { return q.Name == p.Name }) {
			profiles = append(profiles, p)
		}
	}
	slices.SortFunc(profiles, func(a, b contractor.Profile) int { return strings.Compare(a.Name, b.Name) })
	return profiles
}

func Contractor(tool string) (contractor.Profile, bool) {
	for _, p := range Contractors() {
		if p.ToolName() == tool {
			return p, true
		}
	}
	return contractor.Profile{}, false
}
