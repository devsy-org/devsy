//go:build !unix

package specbuild

import "os"

const documentOpenFlags = os.O_RDONLY
