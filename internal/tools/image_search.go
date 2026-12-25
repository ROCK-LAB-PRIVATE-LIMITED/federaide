package tools

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/publichttp"
)

func imageURL(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Port() == "" || u.Port() == "443")
}

func SearchWebImages(ctx context.Context, workspace string, args map[string]any) string {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return publichttp.Dial(ctx, dialer, network, addr)
	}, TLSHandshakeTimeout: 10 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 18 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if !imageURL(r.URL) || len(via) > 4 {
			return errors.New("invalid image redirect")
		}
		return nil
	}}
	return searchImages(ctx, client, workspace, args, config.LoadGlobalSettings())
}

func imageResponse(ctx context.Context, c *http.Client, addr string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil || !imageURL(req.URL) {
		return nil, errors.New("expected HTTPS image URL")
	}
	req.Header.Set("User-Agent", "FEDERaiDE image search/1.0")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("image service returned HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// Normalize through the existing bounded attachment pipeline, including the
// separate iSH decoder. Base64 is generated only when sending to a vision model.
func searchPNG(ctx context.Context, c *http.Client, addr string) (string, error) {
	var body io.Reader
	// Google may supply a small data URI instead of a thumbnail URL.
	if strings.HasPrefix(addr, "data:image/") {
		header, data, ok := strings.Cut(addr, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return "", errors.New("invalid image data URI")
		}
		body = base64.NewDecoder(base64.StdEncoding, strings.NewReader(data))
	} else {
		response, err := imageResponse(ctx, c, addr)
		if err != nil {
			return "", err
		}
		defer response.Close()
		body = response
	}
	f, err := os.CreateTemp("", "federaide-image-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	limit := int64(16 << 20)
	if lowMemoryPDF.Load() {
		limit = 4 << 20
	}
	n, err := io.Copy(f, io.LimitReader(body, limit+1))
	err = errors.Join(err, f.Close())
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", errors.New("image too large")
	}
	paths, err := AttachmentPNGs(ctx, f.Name(), 1)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", errors.New("empty image")
	}
	return paths[0], nil
}

func searchImages(ctx context.Context, c *http.Client, workspace string, args map[string]any, gs config.GlobalSettings) string {
	limit := config.ImageSearchCount.Value(gs.IDELimits, lowMemoryPDF.Load())
	q, _ := args["query"].(string)
	q = strings.TrimSpace(q)
	if q == "" {
		return "Error: query is required"
	}
	dir, _ := args["download_dir"].(string)
	if dir != "" {
		_, rel, err := GetSafePath(workspace, dir)
		if err != nil {
			return "Error: invalid download directory"
		}
		dir = rel
	}
	_, frames, _ := ImageRequestLimits()
	count := min(limit, frames)
	if v, ok := args["count"]; ok {
		n, err := strconv.Atoi(fmt.Sprint(v))
		if err != nil || n < 1 {
			return "Error: count must be a positive integer"
		}
		count = min(count, n)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	google := gs.ImageSearchProvider == "google"
	var hits []imageHit
	var err error
	if google {
		hits, err = googleImages(ctx, gs.SearXNGURL, q)
	} else {
		hits, err = openverseImages(ctx, c, q, count)
	}
	if err != nil {
		return "Error: " + err.Error()
	}
	var out strings.Builder
	if google {
		out.WriteString("Google Images via SearXNG. Reuse without permission may infringe copyright. Verify each source's licence before reuse.\n")
	}
	seen := map[string]bool{}
	found := 0
	for _, hit := range hits {
		if found == count {
			break
		}
		if ctx.Err() != nil {
			break
		}
		if hit.URL == "" || strings.HasPrefix(hit.URL, "data:") || seen[hit.URL] {
			continue
		}
		seen[hit.URL] = true
		preview, err := searchPNG(ctx, c, hit.Thumbnail)
		usedOriginal := err != nil
		if err != nil {
			preview, err = searchPNG(ctx, c, hit.URL)
			if err != nil {
				continue
			}
		}
		found++
		var metadata strings.Builder
		fmt.Fprintf(&metadata, "%d. %s", found, hit.Title)
		if google {
			metadata.WriteString(" (licence unknown)")
		} else {
			fmt.Fprintf(&metadata, " — %s (%s %s)", hit.Creator, hit.License, hit.LicenseURL)
		}
		fmt.Fprintf(&metadata, "\nSource: %s\nImage: %s\n", hit.Source, hit.URL)
		if dir != "" {
			path := preview
			if !usedOriginal {
				path, err = searchPNG(ctx, c, hit.URL)
			}
			if err != nil {
				path = preview
				metadata.WriteString("Original unavailable. Saving preview.\n")
			}
			name := filepath.Join(dir, fmt.Sprintf("image-%x.png", sha256.Sum256([]byte(hit.URL))))
			err = writeWorkspaceStream(workspace, name, true, func(f *os.File) error {
				src, err := os.Open(path)
				if err != nil {
					return err
				}
				defer src.Close()
				if _, err = io.Copy(f, src); err != nil {
					return err
				}
				return ctx.Err()
			})
			if err != nil {
				fmt.Fprintf(&metadata, "Download failed: %v\n", err)
			} else {
				fmt.Fprintf(&metadata, "Saved: %s\n", name)
			}
		}
		// Never interpret provider metadata or workspace names as local media tags.
		out.WriteString(strings.NewReplacer("[", "(", "\x1b", "").Replace(metadata.String()))
		fmt.Fprintf(&out, "[Attached Image: %s]\n", preview)
	}
	if found == 0 {
		if ctx.Err() != nil {
			return "Error: " + ctx.Err().Error()
		}
		return "No usable image results."
	}
	return out.String()
}

type imageHit struct {
	Title, Thumbnail, URL, Creator, License string
	Source                                  string `json:"foreign_landing_url"`
	LicenseURL                              string `json:"license_url"`
}

func openverseImages(ctx context.Context, c *http.Client, q string, count int) ([]imageHit, error) {
	body, err := imageResponse(ctx, c, "https://api.openverse.org/v1/images/?q="+url.QueryEscape(q)+"&page_size="+strconv.Itoa(min(20, count*2)))
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var response struct{ Results []imageHit }
	if err = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&response); err != nil {
		return nil, errors.New("invalid Openverse response")
	}
	return response.Results, nil
}

// Only the explicitly configured SearXNG service may be local. All image
// URLs it returns go through the same public HTTPS client as Openverse.
func googleImages(ctx context.Context, base, q string) ([]imageHit, error) {
	base = strings.TrimSpace(base)
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("configure a valid /settings searxng_url for Google Images")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/search"
	u.RawQuery = url.Values{"format": {"json"}, "q": {q}, "engines": {"google images"}, "safesearch": {"1"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid SearXNG request")
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Google Images requires a reachable SearXNG instance. Check /settings searxng_url")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SearXNG HTTP %d. Check the instance URL and JSON search access", resp.StatusCode)
	}
	var result struct {
		Results []struct {
			Title, URL, Engine string
			Image              string `json:"img_src"`
			Thumbnail          string `json:"thumbnail_src"`
		}
		Failures []json.RawMessage `json:"unresponsive_engines"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil || result.Results == nil {
		return nil, errors.New("expected SearXNG JSON results. Enable JSON search on the instance")
	}
	var hits []imageHit
	for _, r := range result.Results {
		if !strings.EqualFold(r.Engine, "google images") || r.Image == "" {
			continue
		}
		hits = append(hits, imageHit{Title: r.Title, URL: r.Image, Thumbnail: r.Thumbnail, Source: r.URL})
	}
	if len(hits) == 0 && (len(result.Failures) > 0 || len(result.Results) > 0) {
		return nil, errors.New("Google Images unavailable. Check the google images engine on your SearXNG instance")
	}
	return hits, nil
}
