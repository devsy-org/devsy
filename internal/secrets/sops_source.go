package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

const (
	SOPSFormatter    = "sops"
	SOPSFormatYAML   = "yaml"
	SOPSFormatJSON   = "json"
	SOPSFormatDotenv = "dotenv"
)

// SOPSSource resolves values from one SOPS-encrypted document. A source is
// command-scoped: decrypted values are cached in memory for the lifetime of the
// source instance.
type SOPSDecryptor struct {
	Data func(encrypted []byte, format string) ([]byte, error)
	File func(path, format string) ([]byte, error)
}

var sopsDecryptor = SOPSDecryptor{
	Data: func([]byte, string) ([]byte, error) { return nil, errSOPSUnavailable },
	File: func(string, string) ([]byte, error) { return nil, errSOPSUnavailable },
}

var errSOPSUnavailable = errors.New("SOPS decryption is not available in this program")

func SetSOPSDecryptor(decryptor SOPSDecryptor) {
	sopsDecryptor = decryptor
}

type SOPSSource struct {
	name      string
	path      string
	format    string
	encrypted []byte

	once     sync.Once
	data     map[string]string
	err      error
	loadHook func()
}

func NewSOPSSource(name, filePath, format string) *SOPSSource {
	return &SOPSSource{name: name, path: filePath, format: format}
}

// NewSOPSDataSource is used for repository inspection where the encrypted file
// is read directly from a Git revision without being materialized on disk.
func NewSOPSDataSource(name, logicalPath, format string, encrypted []byte) *SOPSSource {
	return &SOPSSource{
		name:      name,
		path:      logicalPath,
		format:    format,
		encrypted: append([]byte(nil), encrypted...),
	}
}

func (s *SOPSSource) Get(ctx context.Context, name string) (ResolvedSecret, error) {
	if err := ctx.Err(); err != nil {
		return ResolvedSecret{}, err
	}
	if s == nil {
		return ResolvedSecret{}, fmt.Errorf("SOPS secret source is nil")
	}
	s.once.Do(func() { s.data, s.err = s.load(context.Background()) })
	if err := ctx.Err(); err != nil {
		return ResolvedSecret{}, err
	}
	if s.err != nil {
		return ResolvedSecret{}, s.err
	}
	value, ok := s.data[name]
	if !ok {
		return ResolvedSecret{}, fmt.Errorf(
			"secret %q was not found in SOPS source %q",
			name,
			s.name,
		)
	}
	return ResolvedSecret{Name: name, Value: value, Sensitive: true, Source: s.name}, nil
}

// Validate forces decryption and document validation without exposing values.
func (s *SOPSSource) Validate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.once.Do(func() { s.data, s.err = s.load(context.Background()) })
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.err
}

func (s *SOPSSource) load(ctx context.Context) (map[string]string, error) {
	if s.loadHook != nil {
		s.loadHook()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	format, err := normalizeSOPSFormat(s.format, s.path)
	if err != nil {
		return nil, err
	}
	plaintext, err := s.decrypt(format)
	if err != nil {
		return nil, err
	}
	values, err := parseSOPSDocument(plaintext, format)
	if err != nil {
		return nil, fmt.Errorf("failed to load SOPS source %q: %w", s.name, err)
	}
	return values, nil
}

func (s *SOPSSource) decrypt(format string) ([]byte, error) {
	var (
		plaintext []byte
		err       error
	)
	if s.encrypted != nil {
		plaintext, err = sopsDecryptor.Data(s.encrypted, format)
	} else {
		if s.path == "" {
			return nil, fmt.Errorf("SOPS source %q has no path", s.name)
		}
		if _, statErr := os.Stat(s.path); statErr != nil {
			return nil, fmt.Errorf("read SOPS source %q: %w", s.name, statErr)
		}
		plaintext, err = sopsDecryptor.File(s.path, format)
	}
	if err != nil {
		// Error must not include encrypted/decrypted document contents.
		return nil, fmt.Errorf("failed to decrypt SOPS source %q: %w", s.name, err)
	}
	return plaintext, nil
}

func normalizeSOPSFormat(explicit, filePath string) (string, error) {
	format := strings.ToLower(strings.TrimSpace(explicit))
	if format == "" {
		return inferSOPSFormat(filePath)
	}
	return canonicalSOPSFormat(format)
}

func inferSOPSFormat(filePath string) (string, error) {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".yaml", ".yml":
		return SOPSFormatYAML, nil
	case ".json":
		return SOPSFormatJSON, nil
	case ".env":
		return SOPSFormatDotenv, nil
	default:
		return "", fmt.Errorf(
			"cannot determine SOPS format for %q; set format to yaml, json, or dotenv",
			filePath,
		)
	}
}

func canonicalSOPSFormat(format string) (string, error) {
	switch format {
	case SOPSFormatYAML, SOPSFormatJSON, SOPSFormatDotenv:
		return format, nil
	case "env":
		return SOPSFormatDotenv, nil
	default:
		return "", fmt.Errorf(
			"unsupported SOPS format %q; expected yaml, json, or dotenv",
			format,
		)
	}
}

// decodeSOPSJSON decodes a single JSON value from plaintext, preserving
// large integers via json.Number, and rejects any trailing content after
// the first value (e.g. a second top-level value or stray text) that
// json.Decoder would otherwise silently ignore.
func decodeSOPSJSON(plaintext []byte, raw *map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.UseNumber()
	if err := decoder.Decode(raw); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("unexpected trailing data after JSON document")
		}
		return fmt.Errorf("unexpected trailing data after JSON document: %w", err)
	}
	return nil
}

func parseSOPSDocument(plaintext []byte, format string) (map[string]string, error) {
	if format == SOPSFormatDotenv {
		values, err := godotenv.Unmarshal(string(plaintext))
		if err != nil {
			return nil, fmt.Errorf("parse dotenv document: %w", err)
		}
		return values, nil
	}

	var raw map[string]any
	var err error
	if format == SOPSFormatJSON {
		err = decodeSOPSJSON(plaintext, &raw)
	} else {
		err = yaml.Unmarshal(plaintext, &raw)
	}
	if err != nil {
		return nil, fmt.Errorf("parse %s document: %w", format, err)
	}
	if raw == nil {
		return map[string]string{}, nil
	}

	out := make(map[string]string, len(raw))
	for key, value := range raw {
		scalar, err := stringifySecretScalar(value)
		if err != nil {
			return nil, fmt.Errorf("secret %q: %w", key, err)
		}
		out[key] = scalar
	}
	return out, nil
}

func stringifySecretScalar(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case bool, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64, json.Number:
		return fmt.Sprint(v), nil
	case nil:
		return "", fmt.Errorf("value is null; only scalar non-null values are supported")
	default:
		return "", fmt.Errorf("value is not a scalar; nested objects and arrays are not supported")
	}
}
