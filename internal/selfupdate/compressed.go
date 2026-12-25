package selfupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/creativeprojects/go-selfupdate/update"
)

func updateFromCompressed(ctx context.Context, url, target string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}

	reader, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	binary, err := io.ReadAll(reader)
	if err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	return update.Apply(bytes.NewReader(binary), update.Options{TargetPath: target})
}
