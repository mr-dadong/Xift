package filter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestSaveLoadUserRulesConcurrent runs one writer engine saving rules and
// several reader engines loading the same file for one second. Every load
// must succeed with a complete rule set, and the last save must survive.
func TestSaveLoadUserRulesConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	writer := NewRuleEngine(RuleEngineConfig{})
	reader := NewRuleEngine(RuleEngineConfig{})

	seed := UserRule{ID: "r1", Kind: RuleKindGlob, Pattern: "*.tmp0", Action: ActionHardExclude, Enabled: true}
	if err := writer.AddUserRule(seed); err != nil {
		t.Fatalf("seed AddUserRule: %v", err)
	}
	if err := writer.SaveUserRules(path); err != nil {
		t.Fatalf("seed SaveUserRules: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var saveErrs, loadErrs atomic.Int64
	var lastSave atomic.Int64

	wg.Add(1)
	go func() { // daemon saving user rules
		defer wg.Done()
		for i := int64(1); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			rule := UserRule{ID: "r1", Kind: RuleKindGlob, Pattern: fmt.Sprintf("*.tmp%d", i), Action: ActionHardExclude, Enabled: true}
			if err := writer.AddUserRule(rule); err != nil {
				saveErrs.Add(1)
				t.Errorf("concurrent AddUserRule failed: %v", err)
				continue
			}
			if err := writer.SaveUserRules(path); err != nil {
				saveErrs.Add(1)
				t.Errorf("concurrent SaveUserRules failed: %v", err)
				continue
			}
			lastSave.Store(i)
		}
	}()

	for g := 0; g < 3; g++ { // daemons/CLIs loading the same file
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := reader.LoadUserRules(path); err != nil {
					loadErrs.Add(1)
					t.Errorf("concurrent LoadUserRules failed: %v", err)
					continue
				}
				if got := len(reader.UserRules()); got != 1 {
					loadErrs.Add(1)
					t.Errorf("loaded %d rules, want 1", got)
				}
			}
		}()
	}

	time.Sleep(1 * time.Second)
	close(stop)
	wg.Wait()

	if s, l := saveErrs.Load(), loadErrs.Load(); s != 0 || l != 0 {
		t.Fatalf("saveErrors = %d, loadErrors = %d; both must be zero", s, l)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read final rules file: %v", err)
	}
	var payload persistedRulesFile
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("final rules file is not complete JSON: %q: %v", raw, err)
	}
	want := fmt.Sprintf("*.tmp%d", lastSave.Load())
	if len(payload.Rules) != 1 || payload.Rules[0].Pattern != want {
		t.Fatalf("final rules = %+v, want pattern %q", payload.Rules, want)
	}
}
