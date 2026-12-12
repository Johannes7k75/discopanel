package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// promptPassword reads a password securely from stdin without echoing characters.
func promptPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("cannot prompt for password in non-interactive shell; please provide the password via flag")
	}

	fmt.Fprint(os.Stderr, prompt)
	passBytes, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("failed to read password: %w", err)
	}

	return string(passBytes), nil
}

// promptNewPassword prompts for a new password and confirmation.
func promptNewPassword() (string, error) {
	p1, err := promptPassword("Enter new password: ")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(p1) == "" {
		return "", errors.New("password cannot be empty")
	}

	p2, err := promptPassword("Confirm new password: ")
	if err != nil {
		return "", err
	}

	if p1 != p2 {
		return "", errors.New("passwords do not match")
	}

	return p1, nil
}

// printJSON prints the given structure as formatted JSON.
func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// newTabWriter creates a formatted tabwriter for clean CLI columns.
func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 4, 3, ' ', 0)
}

// formatTimestamp formats protobuf Timestamp into human-readable local time or "-".
func formatTimestamp(ts *timestamppb.Timestamp) string {
	if ts == nil || ts.Seconds == 0 {
		return "-"
	}
	return ts.AsTime().Local().Format("2006-01-02 15:04:05")
}
