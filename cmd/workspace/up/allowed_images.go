package up

import (
	"os"
	"strings"

	"github.com/devsy-org/devsy/internal/imagepolicy"
)

const envAllowedImages = "DEVSY_ALLOWED_IMAGES"

func (cmd *UpCmd) resolveAllowedImages() error {
	if value := os.Getenv(envAllowedImages); len(cmd.AllowImages) == 0 && value != "" {
		cmd.AllowImages = strings.Split(value, ",")
	}
	_, err := imagepolicy.Parse(cmd.AllowImages)
	return err
}
