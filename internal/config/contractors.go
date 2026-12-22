package config

import (
	"errors"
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

// ConfiguredContractors lists saved profiles, including ones that need repair.
func ConfiguredContractors() []contractor.Profile {
	profiles := LoadGlobalSettings().Contractors
	slices.SortStableFunc(profiles, func(a, b contractor.Profile) int { return strings.Compare(a.Name, b.Name) })
	return profiles
}

// ErrContractorProfileChanged indicates that the reviewed profile is no longer current.
var ErrContractorProfileChanged = errors.New("contractor profile changed")

func DeleteContractor(name, revision string) error {
	settings := LoadGlobalSettings()
	index := slices.IndexFunc(settings.Contractors, func(p contractor.Profile) bool {
		return p.Name == name && p.Fingerprint("") == revision
	})
	if index < 0 {
		return ErrContractorProfileChanged
	}
	settings.Contractors = slices.Delete(settings.Contractors, index, index+1)
	return SaveGlobalSettings(settings)
}
