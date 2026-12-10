package apperrors

import (
	"errors"
	"strings"
)

var (
	ErrConflict = errors.New("originalURL already exists")
	ErrNotFound = errors.New("url not found")
	ErrDeleted  = errors.New("url deleted")
)

type ValidationError struct {
	Field   string
	Message string
}

func NewValidationError(field string, message string) *ValidationError {
	return &ValidationError{field, message}
}

func (e *ValidationError) Error() string {
	parts := []string{"validation failed"}
	if e.Field != "" {
		parts = append(parts, e.Field)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	return strings.Join(parts, ": ")
}
