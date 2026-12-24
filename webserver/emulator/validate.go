package emulator

import "strings"

// ValidateName validates an Android AVD name. The rule is shared by the live
// frontend validation and the server so both agree on what is accepted.
func ValidateName(name string) error {
	return validateName(name, false)
}

// ValidateIOSName validates an iOS simulator name. simctl accepts spaces, so
// they are allowed inside the name but not at the edges.
func ValidateIOSName(name string) error {
	return validateName(name, true)
}

func validateName(name string, allowSpaces bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return &ValidationError{Message: "name is required"}
	}
	if len(name) > 64 {
		return &ValidationError{Message: "name must be at most 64 characters"}
	}
	for i, r := range name {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if allowSpaces && r == ' ' {
			valid = true
		}
		if !valid {
			return &ValidationError{Message: "name may contain only letters, numbers, '.', '_' and '-'"}
		}
		if i == 0 && (r == '.' || r == '_' || r == '-') {
			return &ValidationError{Message: "name must start with a letter or number"}
		}
	}
	return nil
}

// ValidationError marks invalid user input (HTTP 400).
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// ConflictError marks a name conflict or invalid state transition (HTTP 409).
type ConflictError struct{ Message string }

func (e *ConflictError) Error() string { return e.Message }

// NotFoundError marks a missing emulator (HTTP 404).
type NotFoundError struct{ Message string }

func (e *NotFoundError) Error() string { return e.Message }
