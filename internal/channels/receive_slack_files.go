package channels

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const slackMaxDownloadBytes = int64(50 * 1024 * 1024)
const slackAttachmentPrefix = "otto-slack-"
const slackAttachmentMaxAge = 24 * time.Hour

func sweepSlackAttachments(dir string, maxAge time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	now := time.Now()
	removed := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), slackAttachmentPrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		age := now.Sub(info.ModTime())
		if age > maxAge {
			if os.Remove(filepath.Join(dir, entry.Name())) == nil {
				removed++
			}
		}
	}
	return removed
}
func downloadSlackFile(ctx context.Context, client *http.Client, dir, url, token, id, name string) (path string, err error) {
	request, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("http %s", resp.Status)
	}
	oversize := func() error { return fmt.Errorf("file is larger than the %d MB limit", slackMaxDownloadBytes>>20) }
	if resp.ContentLength > slackMaxDownloadBytes {
		return "", oversize()
	}
	sanitize := func(s string) string {
		return strings.Map(func(r rune) rune {
			if gfmAlphanumeric(r) || r == '.' || r == '-' || r == '_' {
				return r
			}
			return '_'
		}, s)
	}
	path = filepath.Join(dir, slackAttachmentPrefix+sanitize(id)+"-"+sanitize(name))
	file, err := os.Create(path)
	if err != nil {
		return "", err
	}
	saved := false
	defer func() {
		_ = file.Close()
		if !saved {
			_ = os.Remove(path)
		}
	}()
	var written int64
	buffer := make([]byte, 32*1024)
	for {
		n, e := resp.Body.Read(buffer)
		if n > 0 {
			written += int64(n)
			if written > slackMaxDownloadBytes {
				return path, oversize()
			}
			if err = writeReceiveFile(file, buffer[:n]); err != nil {
				return path, err
			}
		}
		if e != nil {
			if e != io.EOF {
				return path, e
			}
			break
		}
	}
	saved = true
	return path, nil
}
func writeReceiveFile(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
func slackAttachmentNote(ctx context.Context, client *http.Client, dir string, file any, token string) string {
	stringOr := func(key, fallback string) string {
		if value, ok := slackAtString(file, key); ok {
			return value
		}
		return fallback
	}
	name, id, mime := stringOr("name", "file"), stringOr("id", "nofileid"), stringOr("mimetype", "application/octet-stream")
	url := slackFirstString(slackAtValue(file, "url_private_download"), slackAtValue(file, "url_private"))
	if url == nil {
		return "• " + name + " (" + mime + ") — no download URL available"
	}
	path, err := downloadSlackFile(ctx, client, dir, *url, token, id, name)
	if err == nil {
		return "• " + name + " (" + mime + ") — saved to: " + path
	}
	link := stringOr("permalink", *url)
	return "• " + name + " (" + mime + ") — could not download automatically; URL: " + link
}
func collectSlackAttachments(ctx context.Context, client *http.Client, dir string, content any, token string) string {
	files, ok := slackAtValue(content, "files").([]any)
	if !ok || len(files) == 0 {
		return ""
	}
	notes := make([]string, len(files))
	for start := 0; start < len(files); start += 3 {
		var batch sync.WaitGroup
		for i := start; i < min(start+3, len(files)); i++ {
			i := i
			batch.Add(1)
			go func() { defer batch.Done(); notes[i] = slackAttachmentNote(ctx, client, dir, files[i], token) }()
		}
		batch.Wait()
	}
	return "[Attachment(s) from the user — read them from these local paths and act on them:]\n" + strings.Join(notes, "\n")
}
