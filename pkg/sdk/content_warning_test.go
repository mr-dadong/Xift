package sdk

import (
	"testing"

	"github.com/mr-dadong/Xift/pkg/querymsg"
)

func TestContentWarningConstant(t *testing.T) {
	if !contentIndexDisabled([]string{querymsg.ContentDisabledWarning}) {
		t.Fatal("SDK does not recognize the query engine's content-disabled warning")
	}
	if contentIndexDisabled([]string{"content: L2 content index not enabled"}) {
		t.Fatal("SDK recognized an unrelated warning as content-disabled")
	}
	if !contentIndexDisabled([]string{"content: full-text search is not enabled (different wording)"}) {
		t.Fatal("SDK did not apply the cross-version substring fallback")
	}
}
