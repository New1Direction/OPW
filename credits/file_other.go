//go:build !unix

package credits

import (
	"errors"
	"os"
)

func privateFile(string, int, os.FileMode) (*os.File, error) {
	return nil, errors.New("credit ledger requires Unix file ownership checks")
}
