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

package gitauth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/selfupdate"
	"github.com/rock-lab/fedlite/internal/termux"
	"github.com/rock-lab/fedlite/internal/worker"
	"golang.org/x/crypto/chacha20poly1305"
)

// ValidateRemoteURL accepts an HTTPS repository URL with credentials supplied separately.
func ValidateRemoteURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return "", errors.New(i18n.T("git_remote_https_required", "Enter an HTTPS repository URL without embedded credentials, a query, or a fragment."))
	}
	return u.String(), nil
}

func CompromisedMessage() string {
	return i18n.T("git_credential_security_alert", "Security alert: The Git credential was probed or intercepted. Rotate your token immediately.")
}

// RunRemote runs one authenticated Git invocation. Every fetch, clone, or push
// receives a fresh single-use capability and the same credential restrictions.
func RunRemote(ctx context.Context, dir, remoteURL, username string, pat []byte, onCompromised func(), gitArgs []string, afterURL ...string) (string, error) {
	defer clear(pat)
	target, err := ValidateRemoteURL(remoteURL)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(target)
	if len(pat) != 0 {
		if username = strings.TrimSpace(username); username == "" {
			username = "git"
		}
		u.User = url.User(username)
	}
	args := []string{"-c", "credential.helper=", "-c", "credential.useHttpPath=true",
		"-c", "http.followRedirects=false", "-c", "http.sslVerify=true", "-c", "http.saveCookies=false", "-c", "http.cookieFile=",
		"-c", "http." + target + ".sslVerify=true", "-c", "http." + target + ".followRedirects=false",
		"-c", "http." + target + ".saveCookies=false", "-c", "http." + target + ".cookieFile=",
		"-c", "core.hooksPath=" + os.DevNull}
	if u.User != nil {
		// Git may drop URL userinfo when it asks the credential subsystem to
		// retry after a challenge. Supply the username for this repository.
		args = append(args, "-c", "credential."+target+".username="+username)
	}
	args = append(args, gitArgs...)
	args = append(args, "--", u.String())
	args = append(args, afterURL...)
	output := remoteOutput{buf: *bytes.NewBuffer(make([]byte, 0, 64<<10))}
	err = withAskpass(ctx, pat, u.String(), onCompromised, func(env []string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = dir, env
		cmd.Stdout, cmd.Stderr = &output, &output
		termux.PrepareGit(ctx, cmd)
		return cmd.Run()
	})
	defer clear(output.buf.Bytes())
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if len(pat) != 0 {
		// A remote or proxy can echo an encoded credential in diagnostics.
		// Keep all authenticated command output out of the UI and logs.
		if err != nil {
			return "", fmt.Errorf(i18n.T("git_authenticated_failed", "Authenticated Git command failed: %v"), err)
		}
		return "", nil
	}
	return strings.TrimSpace(output.buf.String()), err
}

type remoteOutput struct{ buf bytes.Buffer }

func (b *remoteOutput) Write(p []byte) (int, error) {
	n := min(len(p), (64<<10)-b.buf.Len())
	_, err := b.buf.Write(p[:n])
	return len(p), err
}

func passwordPromptMatches(prompt, target string) bool {
	prompt = strings.TrimSpace(prompt)
	value, ok := strings.CutPrefix(prompt, "Password for '")
	if !ok {
		return false
	}
	value, ok = strings.CutSuffix(value, "':")
	if !ok {
		return false
	}
	actual, err := url.Parse(value)
	want, targetErr := url.Parse(target)
	return err == nil && targetErr == nil && actual.Scheme == want.Scheme &&
		strings.EqualFold(actual.Host, want.Host) && actual.User.Username() == want.User.Username() &&
		strings.Trim(actual.Path, "/") == strings.Trim(want.Path, "/")
}

// RunAskpassClient runs as a short-lived subprocess invoked by Git via GIT_ASKPASS.
// Usage: fedlite --git-askpass-client <host:port> <claimedFile> <alarmFile> <targetURL> <git_prompt...>
func RunAskpassClient(args []string) int {
	if len(args) < 5 {
		return 1
	}
	addr := args[0]
	claimedFile := args[1]
	alarmFile := args[2]
	target := args[3]
	prompt := strings.Join(args[4:], " ")

	if !passwordPromptMatches(prompt, target) {
		if strings.HasPrefix(prompt, "Password for ") {
			_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		}
		return 1
	}
	// Never reconnect if already claimed in this Git invocation (prevents tripping honeypot).
	if _, err := os.Stat(claimedFile); err == nil {
		return 1
	}

	capability, err := hex.DecodeString(os.Getenv("FEDLITE_GIT_ASKPASS_CAPABILITY"))
	defer clear(capability)
	_ = os.Unsetenv("FEDLITE_GIT_ASKPASS_CAPABILITY")
	if err != nil || len(capability) != 32 {
		return 1
	}

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	aead, err := chacha20poly1305.NewX(capability)
	if err != nil {
		return 1
	}
	var nonce [chacha20poly1305.NonceSizeX]byte
	if _, err := io.ReadFull(conn, nonce[:]); err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}
	proof := askpassProof(capability, nonce[:])
	defer clear(proof)
	if _, err := conn.Write(proof); err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}

	var lenBuf [4]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}
	size := binary.BigEndian.Uint32(lenBuf[:])
	if size > 1024*1024 {
		return 1
	}
	sealed := make([]byte, size)
	defer clear(sealed)
	if _, err := io.ReadFull(conn, sealed); err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}
	cred, err := aead.Open(sealed[:0], nonce[:], sealed, nil)
	if err != nil {
		_ = os.WriteFile(alarmFile, []byte("INTERCEPTED"), 0o600)
		return 1
	}
	defer clear(cred)
	_ = os.WriteFile(claimedFile, []byte("OK"), 0o600)
	_, err = os.Stdout.Write(cred)
	clear(cred)
	if err != nil {
		return 1
	}
	if _, err := os.Stdout.Write([]byte{'\n'}); err != nil {
		return 1
	}
	return 0
}

func askpassProof(key, nonce []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("fedlite-git-askpass"))
	_, _ = mac.Write(nonce)
	return mac.Sum(nil)
}

// withAskpass starts a single-use localhost credential broker with a
// post-claim honeypot and pre-emption tripwire, executes fn(env), and burns the secret.
func withAskpass(ctx context.Context, pat []byte, target string, onCompromised func(), fn func(env []string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	baseEnv := make([]string, 0, len(os.Environ())+5)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "GIT_TRACE") || strings.HasPrefix(key, "GIT_CONFIG_") {
			continue
		}
		switch key {
		case "FEDERAIDE_GIT_PASSWORD", "FEDLITE_GIT_ASKPASS_CAPABILITY", "GIT_ASKPASS", "GIT_TERMINAL_PROMPT", "GIT_SSL_NO_VERIFY",
			"GIT_CURL_VERBOSE", "SSLKEYLOGFILE", "GIT_ALLOW_PROTOCOL", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR",
			"GIT_INDEX_FILE", "GIT_PREFIX", "GIT_NAMESPACE", "LC_ALL":
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	baseEnv = append(baseEnv, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "LC_ALL=C", "GIT_SSL_NO_VERIFY=false")

	if len(pat) == 0 {
		return fn(append(baseEnv, "GIT_ASKPASS="+os.DevNull))
	}

	secret := pat
	defer clear(secret)
	zeroSecret := func() {
		for i := range secret {
			secret[i] = 0
		}
	}

	capability := make([]byte, 32)
	defer clear(capability)
	if _, err := io.ReadFull(rand.Reader, capability); err != nil {
		zeroSecret()
		return err
	}

	tempDir, err := os.MkdirTemp("", "fedlite-git-auth-")
	if err != nil {
		zeroSecret()
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tempDir, 0o700)
	}
	defer os.RemoveAll(tempDir)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		zeroSecret()
		return err
	}

	var (
		mu          sync.Mutex
		stopping    bool
		tokenBurned bool
		honeypotHit bool
		activeConn  net.Conn
		brokerDone  = make(chan struct{})
	)

	go func() {
		defer close(brokerDone)
		defer worker.Recover(nil)
		for {
			if tcpLn, ok := ln.(*net.TCPListener); ok {
				_ = tcpLn.SetDeadline(time.Now().Add(250 * time.Millisecond))
			}
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				mu.Lock()
				stop := stopping
				mu.Unlock()
				if stop {
					return
				}
				if ne, ok := acceptErr.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}

			mu.Lock()
			if stopping {
				mu.Unlock()
				_ = conn.Close()
				return
			}
			activeConn = conn
			mu.Unlock()

			func(c net.Conn) {
				defer func() {
					_ = c.Close()
					mu.Lock()
					if activeConn == c {
						activeConn = nil
					}
					mu.Unlock()
				}()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				var nonce [chacha20poly1305.NonceSizeX]byte
				if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
					return
				}
				if _, err := c.Write(nonce[:]); err != nil {
					return
				}
				var supplied [sha256.Size]byte
				defer clear(supplied[:])
				if _, err := io.ReadFull(c, supplied[:]); err != nil {
					return
				}
				expected := askpassProof(capability, nonce[:])
				matches := hmac.Equal(supplied[:], expected)
				clear(expected)
				if !matches {
					return
				}

				mu.Lock()
				if tokenBurned {
					honeypotHit = true
					stopping = true
					mu.Unlock()
					return
				}
				tokenBurned = true
				aead, err := chacha20poly1305.NewX(capability)
				if err != nil {
					zeroSecret()
					mu.Unlock()
					return
				}
				sealed := aead.Seal(nil, nonce[:], secret, nil)
				zeroSecret()
				mu.Unlock()
				defer clear(sealed)
				var lenBuf [4]byte
				binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
				_, _ = c.Write(lenBuf[:])
				_, _ = c.Write(sealed)
			}(conn)

			mu.Lock()
			stop := stopping
			mu.Unlock()
			if stop {
				return
			}
		}
	}()

	exePath, err := selfupdate.Executable()
	if err != nil {
		exePath = os.Args[0]
	}

	claimedFile := filepath.ToSlash(filepath.Join(tempDir, "claimed.ok"))
	alarmFile := filepath.ToSlash(filepath.Join(tempDir, "intercepted.alarm"))
	capEnv := "FEDLITE_GIT_ASKPASS_CAPABILITY=" + hex.EncodeToString(capability)
	addr := ln.Addr().String()

	var helperCmd string
	if runtime.GOOS == "windows" {
		helperCmd = filepath.Join(tempDir, "askpass.cmd")
		script := fmt.Sprintf("@echo off\r\n\"%s\" --git-askpass-client \"%s\" \"%s\" \"%s\" \"%s\" %%*\r\n",
			exePath, addr, filepath.FromSlash(claimedFile), filepath.FromSlash(alarmFile), strings.ReplaceAll(target, "%", "%%"))
		if wErr := os.WriteFile(helperCmd, []byte(script), 0o700); wErr != nil {
			_ = ln.Close()
			<-brokerDone
			zeroSecret()
			return wErr
		}
	} else {
		helperCmd = filepath.Join(tempDir, "askpass.sh")
		q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
		script := fmt.Sprintf("#!/bin/sh\nexec %s --git-askpass-client %s %s %s %s \"$@\"\n",
			q(exePath), q(addr), q(claimedFile), q(alarmFile), q(target))
		if wErr := os.WriteFile(helperCmd, []byte(script), 0o700); wErr != nil {
			_ = ln.Close()
			<-brokerDone
			zeroSecret()
			return wErr
		}
		_ = os.Chmod(helperCmd, 0o700)
	}

	env := append(baseEnv, "GIT_ASKPASS="+helperCmd, capEnv)
	runErr := fn(env)

	// Teardown & tripwire verification
	mu.Lock()
	stopping = true
	connToKill := activeConn
	mu.Unlock()
	_ = ln.Close()
	if connToKill != nil {
		_ = connToKill.Close()
	}

	select {
	case <-brokerDone:
	case <-time.After(4 * time.Second):
		if onCompromised != nil {
			onCompromised()
		}
	}

	zeroSecret()
	_, legitClaimed := os.Stat(claimedFile)
	_, alarmFlagged := os.Stat(alarmFile)

	mu.Lock()
	burned := tokenBurned
	honey := honeypotHit
	mu.Unlock()

	if honey || alarmFlagged == nil || (burned && legitClaimed != nil) {
		if onCompromised != nil {
			onCompromised()
		}
	}
	return runErr
}
