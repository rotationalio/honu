package metadata

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"go.rtnl.ai/honu/pkg/errors"
	"golang.org/x/text/unicode/norm"
)

// CanonicalName returns the form in which a database, collection, or index name is
// stored and compared: the name normalized to Unicode NFC and then lowercased. Names
// are case-insensitive, so names with the same canonical form are the same name; for
// example "Reef", "REEF", and "reef" are all "reef". The canonical form is hashed to
// derive IDs and used for file names, so it must never change.
func CanonicalName(s string) string {
	return strings.ToLower(norm.NFC.String(s))
}

// Names in Honu identify databases, collections, and indexes. In order to ensure a
// consistent development experience, names cannot be any string, but must follow a
// specific set of rules. Names are case-insensitive, must not contain spaces or
// punctuation except for underscores and dashes, and must not start with a number.
//
// The canonical form of the name (see CanonicalName) is validated, since that is the
// form that is stored, so a name with a letter written as a base letter and a
// combining accent is valid if it composes to a letter.
func ValidateName(s string) error {
	s = CanonicalName(s)
	if s == "" {
		return errors.ErrEmptyName
	}

	for i, c := range s {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' && c != '-' {
			return fmt.Errorf("%w: invalid character '%c' at position %d", errors.ErrNameChar, c, i)
		}

		if i == 0 && (unicode.IsDigit(c) || c == '-') {
			return errors.ErrNameDigitStart
		}
	}

	return nil
}

var identifierRE = regexp.MustCompile(`^[\p{L}_][\p{L}\p{Nd}_-]*$`)

// Name identifier validation uses a regular expression to quickly check if the name
// is valid. This method is primarily used for benchmark comparisons and test coverage
// validation since the ValidateName method actually has better benchmark performance.
func ValidateNameRegex(s string) error {
	if !identifierRE.MatchString(CanonicalName(s)) {
		return errors.ErrInvalidName
	}
	return nil
}
