package gitauth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/i18n"
)

type AccessError string

const (
	PublicTeam   AccessError = "team_repo_public"
	UnknownTeam  AccessError = "team_repo_unverified"
	PublicRelay  AccessError = "relay_repo_public"
	UnknownRelay AccessError = "relay_repo_unverified"
)

func (e AccessError) Error() string {
	switch e {
	case PublicTeam:
		return i18n.T(string(e), "Public team repository blocked. Use a private repository for your team and chats.")
	case PublicRelay:
		return i18n.T(string(e), "Public relay. Anyone can read team identities and message metadata. Use a private relay if possible.")
	case UnknownRelay:
		return i18n.T(string(e), "Relay privacy could not be verified. Team identities and message metadata may be public.")
	default:
		return i18n.T(string(e), "Team repository blocked. Could not verify privacy. Check the HTTPS clone URL and connection.")
	}
}

// Probe the Git read endpoint, not the web page (a sign-in page can return
// 200). No Git subprocess, cookies, PAT, username or credential helpers.
// Never follow redirects or accept an outage as evidence of privacy.
func CheckRepositoryAccess(ctx context.Context, raw string, relay bool) error {
	target, err := ValidateRemoteURL(raw)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(target, "/")+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "git/FEDERaiDE")
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("Cache-Control", "no-cache")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err == nil {
		defer res.Body.Close()
		if res.StatusCode == http.StatusUnauthorized && res.Header.Get("WWW-Authenticate") != "" {
			return nil
		}
		if res.StatusCode == http.StatusOK && strings.EqualFold(strings.TrimSpace(strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0]), "application/x-git-upload-pack-advertisement") {
			if relay {
				return PublicRelay
			}
			return PublicTeam
		}
	}
	if relay {
		return UnknownRelay
	}
	return UnknownTeam
}
