package sdk

import (
	"testing"

	"github.com/mr-dadong/Xift/internal/query"
)

func TestContentWarningConstant(t *testing.T) {
	if !contentIndexDisabled([]string{query.ContentDisabledWarning}) {
		t.Fatal("SDK does not recognize the query engine's content-disabled warning")
	}
	if contentIndexDisabled([]string{"content: L2 content index not enabled"}) {
		t.Fatal("SDK recognized an unrelated warning as content-disabled")
	}
}
