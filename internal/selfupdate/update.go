// Package selfupdate installs versioned binaries from the project's GitHub releases.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/rock-lab/fedlite"
)

const repo = "ROCK-LAB-PRIVATE-LIMITED/federaide"

var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type Progress struct {
	Bytes atomic.Int64
	Total atomic.Int64
}

func (p *Progress) Write(b []byte) (int, error) {
	p.Bytes.Add(int64(len(b)))
	return len(b), nil
}

func assetName(tag string, iphone bool) (string, error) {
	switch {
	case iphone:
		return "federaide-iphone-" + tag, nil
	case (runtime.GOOS == "android" || runtime.GOOS == "linux") && (runtime.GOARCH == "arm" || runtime.GOARCH == "arm64"),
		runtime.GOOS == "darwin" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"):
		return "federaide-" + runtime.GOOS + "-" + runtime.GOARCH + "-" + tag, nil
	case runtime.GOOS == "windows" && runtime.GOARCH == "amd64":
		return "federaide-" + tag + ".exe", nil
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
		return "federaide-" + tag, nil
	}
	return "", fmt.Errorf("no published binary for %s/%s", runtime.GOOS, runtime.GOARCH)
}

func newer(tag, current string) bool {
	a, b := strings.Split(tag[1:], "."), strings.Split(current[1:], ".")
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return len(a[i]) > len(b[i])
		}
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func get(ctx context.Context, client *http.Client, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", req.URL.Path, res.Status)
	}
	return res.Body, nil
}

func checksum(ctx context.Context, client *http.Client, url, name string) (string, error) {
	body, err := get(ctx, client, url)
	if err != nil {
		return "", err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 64<<10))
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == name && len(fields[0]) == sha256.Size*2 {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				return strings.ToLower(fields[0]), nil
			}
		}
	}
	return "", fmt.Errorf("missing SHA-256 checksum for %s", name)
}

// InstallLatest returns the installed tag, or an empty string if already current.
func InstallLatest(ctx context.Context, client *http.Client, dest string, iphone bool, progress *Progress) (string, error) {
	body, err := get(ctx, client, "https://api.github.com/repos/"+repo+"/releases/latest")
	if err != nil {
		return "", err
	}
	var release struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string
			Size int64
		}
	}
	err = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&release)
	body.Close()
	if err != nil {
		return "", err
	}
	if !tagPattern.MatchString(release.Tag) || !tagPattern.MatchString(fedlite.Version()) {
		return "", errors.New("invalid release version")
	}
	if !newer(release.Tag, fedlite.Version()) {
		return "", nil
	}
	name, err := assetName(release.Tag, iphone)
	if err != nil {
		return "", err
	}
	var size int64
	for _, asset := range release.Assets {
		if asset.Name == name {
			size = asset.Size
			break
		}
	}
	if size <= 0 {
		return "", fmt.Errorf("release %s is missing %s", release.Tag, name)
	}
	base := "https://github.com/" + repo + "/releases/download/" + release.Tag + "/"
	want, err := checksum(ctx, client, base+"checksums.txt", name)
	if err != nil {
		return "", err
	}
	dest, err = filepath.EvalSymlinks(dest)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dest)
	if err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".federaide-update-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	body, err = get(ctx, client, base+name)
	if err != nil {
		return "", err
	}
	defer body.Close()
	progress.Total.Store(size)
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash, progress), io.LimitReader(body, size+1))
	if err != nil {
		return "", err
	}
	if n != size || hex.EncodeToString(hash.Sum(nil)) != want {
		return "", errors.New("download failed size or SHA-256 verification")
	}
	if err = f.Chmod(info.Mode().Perm()); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = replaceBinary(path, dest); err != nil {
		return "", err
	}
	return release.Tag, nil
}
