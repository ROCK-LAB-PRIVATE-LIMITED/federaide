package memory

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nlpodyssey/cybertron/pkg/models"
)

const embeddingModelDownloadTimeout = 3600 * time.Second

// EmbeddingDownload reports progress for one file in a local model download.
// A negative Total means the server did not provide a content length.
type EmbeddingDownload struct {
	Model, File  string
	Index, Files int
	Bytes, Total int64
	Done         bool
	Err          error
}

// Cybertron's text encoder supports BERT and reads these files from its
// cache. Fetch missing files here so the application can report real bytes
// and cancel network requests without changing the global HTTP client.
func (e *Engine) downloadEmbeddingModel(ctx context.Context, model string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, embeddingModelDownloadTimeout)
	defer cancel()
	if !filepath.IsLocal(model) {
		return fmt.Errorf("invalid embedding model name %q", model)
	}
	dir := filepath.Join(e.modelsDir, model)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := [...]string{models.DefaultModelConfigFilename, "pytorch_model.bin", "vocab.txt", "tokenizer_config.json"}
	progress := EmbeddingDownload{Model: model, Files: len(files)}
	started := false
	emit := func() {
		if e.onDownload != nil {
			e.onDownload(progress)
		}
	}
	defer func() {
		if started {
			progress.Done, progress.Err = true, err
			emit()
		}
	}()
	for index, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			if statErr != nil && !os.IsNotExist(statErr) {
				return statErr
			}
			started = true
			progress.File, progress.Index, progress.Bytes, progress.Total = name, index+1, 0, -1
			emit()
			if err := fetchEmbeddingFile(ctx, model, name, path, func(done, total int64) {
				progress.Bytes, progress.Total = done, total
				emit()
			}); err != nil {
				return fmt.Errorf("download %s: %w", name, err)
			}
		}
		if index == 0 {
			conf, err := models.ReadCommonModelConfig(dir, "")
			if err != nil {
				return err
			}
			if conf.ModelType != "bert" {
				return fmt.Errorf("model type %q doesn't support the text encoding task", conf.ModelType)
			}
		}
	}
	return nil
}

func fetchEmbeddingFile(ctx context.Context, model, name, dest string, notify func(int64, int64)) error {
	parts := strings.Split(filepath.ToSlash(model), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	endpoint := "https://huggingface.co/" + strings.Join(parts, "/") + "/resolve/main/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Hugging Face returned %s", resp.Status)
	}
	temp, err := os.CreateTemp(filepath.Dir(dest), "."+name+"-*.download")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	notify(0, resp.ContentLength)
	reader := &embeddingProgressReader{Reader: resp.Body, total: resp.ContentLength, notify: notify, next: time.Now().Add(200 * time.Millisecond)}
	if _, err := io.Copy(temp, reader); err != nil {
		return err
	}
	if reader.bytes == 0 || resp.ContentLength >= 0 && reader.bytes != resp.ContentLength {
		return io.ErrUnexpectedEOF
	}
	if err := temp.Chmod(0o644); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), dest); err != nil {
		return err
	}
	notify(reader.bytes, resp.ContentLength)
	return nil
}

type embeddingProgressReader struct {
	io.Reader
	bytes, total int64
	notify       func(int64, int64)
	next         time.Time
}

func (r *embeddingProgressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.bytes += int64(n)
	now := time.Now()
	if n > 0 && !now.Before(r.next) {
		r.notify(r.bytes, r.total)
		r.next = now.Add(200 * time.Millisecond)
	}
	return n, err
}
