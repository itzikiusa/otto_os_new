package apiclient

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"path/filepath"
	"strings"
)

func prepareBody(req ExecuteRequest, vars map[string]any) (string, string, error) {
	switch req.BodyMode {
	case "", "none":
		return "", "", nil
	case "json", "graphql":
		return Substitute(req.Body, vars), "application/json", nil
	case "form":
		pairs := [][2]string{}
		for _, p := range formPairs(req.Body) {
			m := p.(map[string]any)
			pairs = append(pairs, [2]string{Substitute(m["key"].(string), vars), Substitute(m["value"].(string), vars)})
		}
		return encodePairs(pairs), "application/x-www-form-urlencoded", nil
	case "multipart":
		return multipartBody(req.Body, vars)
	default:
		return Substitute(req.Body, vars), "", nil
	}
}

var multipartParamReplacer = strings.NewReplacer("\r", "%0D", "\n", "%0A", "\x00", "", "\\", "\\\\", "\"", "\\\"")

func escapeMultipartParam(s string) string {
	return multipartParamReplacer.Replace(s)
}

func writeMultipartTextField(w *multipart.Writer, key, value string) error {
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"`, escapeMultipartParam(key)))
	part, err := w.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write([]byte(value))
	return err
}

func multipartBody(body string, vars map[string]any) (string, string, error) {
	var buffer bytes.Buffer
	w := multipart.NewWriter(&buffer)
	if strings.HasPrefix(strings.TrimSpace(body), "[") {
		var fields []struct {
			Key            string `json:"key"`
			Type           string `json:"type"`
			Value          string `json:"value"`
			Filename       string `json:"filename"`
			MissingContent bool   `json:"missing_content"`
		}
		if err := json.Unmarshal([]byte(body), &fields); err != nil {
			return "", "", fmt.Errorf("Invalid multipart fields: %w", err)
		}
		for _, f := range fields {
			key := Substitute(f.Key, vars)
			if strings.TrimSpace(key) == "" {
				continue
			}
			if f.Type != "file" {
				if err := writeMultipartTextField(w, key, Substitute(f.Value, vars)); err != nil {
					return "", "", err
				}
				continue
			}
			if f.MissingContent {
				return "", "", fmt.Errorf("Reselect the file for multipart field '%s': history does not retain file contents", key)
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(f.Value))
			if err != nil {
				return "", "", fmt.Errorf("Invalid base64 for multipart field '%s'", key)
			}
			filename := Substitute(f.Filename, vars)
			if filename == "" {
				filename = "file"
			}
			header := textproto.MIMEHeader{}
			header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, escapeMultipartParam(key), escapeMultipartParam(filename)))
			mimes := map[string]string{"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp", "svg": "image/svg+xml", "pdf": "application/pdf", "json": "application/json", "csv": "text/csv", "txt": "text/plain", "xml": "application/xml", "zip": "application/zip", "gz": "application/gzip", "html": "text/html", "htm": "text/html"}
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
			if mime := mimes[ext]; mime != "" {
				header.Set("Content-Type", mime)
			}
			part, err := w.CreatePart(header)
			if err != nil {
				return "", "", err
			}
			if _, err = part.Write(raw); err != nil {
				return "", "", err
			}
		}
	} else {
		for _, p := range formPairs(body) {
			m := p.(map[string]any)
			key := Substitute(m["key"].(string), vars)
			if strings.TrimSpace(key) == "" {
				continue
			}
			if err := writeMultipartTextField(w, key, Substitute(m["value"].(string), vars)); err != nil {
				return "", "", err
			}
		}
	}
	if err := w.Close(); err != nil {
		return "", "", err
	}
	return buffer.String(), w.FormDataContentType(), nil
}
