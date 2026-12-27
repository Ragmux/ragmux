package rag

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// TestIngestSpanErrorIsBounded: whatever the pipeline returns, the span gets a
// constant, and an error no stage claimed gets the generic one.
func TestIngestSpanErrorIsBounded(t *testing.T) {
	leak := errors.New("upstream said: SECRET passage")
	for _, c := range []struct {
		err  error
		want error
	}{
		{leak, errSpanIngest},
		{fmt.Errorf("wrapped: %w", leak), errSpanIngest},
		{&stageError{errSpanEmbed, leak}, errSpanEmbed},
		{fmt.Errorf("wrapped: %w", &stageError{errSpanStore, leak}), errSpanStore},
		{&stageError{errSpanParse, ErrUnsupportedFileType}, errSpanUnsupportedType},
		{&stageError{errSpanParse, fmt.Errorf("docx: %w", ErrTooMuchText)}, errSpanTooMuchText},
		{&stageError{errSpanEmbed, context.DeadlineExceeded}, errSpanTimeout},
		{context.Canceled, errSpanCancelled},
	} {
		if got := ingestSpanError(c.err); got != c.want {
			t.Errorf("ingestSpanError(%v) = %v, want %v", c.err, got, c.want)
		}
	}
	// The wrapper is invisible to whoever reads the message.
	if got := (&stageError{errSpanEmbed, leak}).Error(); got != leak.Error() {
		t.Errorf("message = %q, want the wrapped error's own", got)
	}
}
