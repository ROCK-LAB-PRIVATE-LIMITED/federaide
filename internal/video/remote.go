//go:build !386

package video

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"time"
)

// Media URLs can be supplied by users or remote pages. Resolve and dial only
// public addresses, including after redirects, and never use a proxy or cookies.
func publicMediaClient() *http.Client {
	dialer := &net.Dialer{Timeout: 12 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if !publicMediaIP(ip.Unmap()) {
					continue
				}
				connect, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return connect, nil
				}
			}
			return nil, errors.New("media host has no reachable public address")
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       15 * time.Second,
	}
	return &http.Client{
		Transport: transport, Timeout: 90 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !allowedMediaURL(req.URL) || isYouTubeStreamHost(req.URL.Hostname()) {
				return errors.New("media redirect was refused")
			}
			return nil
		},
	}
}

var nonPublicMediaNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

func publicMediaIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, network := range nonPublicMediaNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func allowedMediaURL(u *url.URL) bool {
	return u != nil && u.User == nil && u.Hostname() != "" &&
		(u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") ||
			u.Scheme == "http" && (u.Port() == "" || u.Port() == "80"))
}

func fetchBytes(ctx context.Context, client *http.Client, source string, limit int64) ([]byte, error) {
	u, err := url.Parse(source)
	if err != nil || !allowedMediaURL(u) || isYouTubeStreamHost(u.Hostname()) {
		return nil, errors.New("media URL is not a public HTTP or HTTPS URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		// HTTP error values can contain a signed media URL. Keep those out of prompts.
		return nil, errors.New("could not connect to the media server")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("media server returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("remote media exceeds the download limit")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("remote media exceeds the download limit")
	}
	return data, err
}

func fetchMedia(ctx context.Context, source, dir string) ([]byte, Result, error) {
	client := publicMediaClient()
	defer client.CloseIdleConnections()
	parsed, _ := url.Parse(source)
	id := youtubeVideoID(parsed)
	if id == "" {
		data, err := fetchBytes(ctx, client, source, mediaLimit)
		return data, Result{}, err
	}

	// Only use YouTube's embedded preview metadata and public poster image.
	// Playback URLs, video streams and captions are not retrieved here.
	result := Result{YouTubePreview: true}
	oembed := "https://www.youtube.com/oembed?format=json&url=" + url.QueryEscape("https://www.youtube.com/watch?v="+id)
	if raw, err := fetchBytes(ctx, client, oembed, 128<<10); err == nil {
		var meta struct {
			Title  string `json:"title"`
			Author string `json:"author_name"`
		}
		if json.Unmarshal(raw, &meta) == nil {
			result.Title, result.Author = meta.Title, meta.Author
		}
	}
	result.Thumbnail = youtubeThumbnail(ctx, client, id, dir)
	return nil, result, nil
}

func youtubeThumbnail(ctx context.Context, client *http.Client, id, dir string) string {
	raw, err := fetchBytes(ctx, client, "https://i.ytimg.com/vi/"+id+"/hqdefault.jpg", 1<<20)
	if err != nil {
		return ""
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 1024 || cfg.Height > 1024 {
		return ""
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	path := filepath.Join(dir, "thumbnail.png")
	if err := savePNG(path, img); err != nil {
		return ""
	}
	return path
}
