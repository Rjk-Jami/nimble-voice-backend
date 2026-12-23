package auth

import (
	"regexp"
	"strings"
	"sync"
	"testing"
)

func TestGuestID_CollisionFreeCUID(t *testing.T) {
	const totalIDs = 2000
	const workers = 20
	perWorker := totalIDs / workers

	legacyPattern := regexp.MustCompile(`^user\d{8}\d{3}$`)

	results := make(chan string, totalIDs)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				results <- GenerateGuestID()
			}
		}()
	}

	wg.Wait()
	close(results)

	seen := make(map[string]struct{}, totalIDs)
	for id := range results {
		if id == "" {
			t.Fatal("generated empty guest ID")
		}
		if legacyPattern.MatchString(id) {
			t.Fatalf("generated legacy daily guest ID format: %q", id)
		}
		if !strings.HasPrefix(id, "c") {
			t.Fatalf("expected CUID starting with 'c', got %q", id)
		}
		if _, exists := seen[id]; exists {
			t.Fatalf("collision detected for guest ID %q", id)
		}
		seen[id] = struct{}{}
	}

	if len(seen) != totalIDs {
		t.Fatalf("expected %d unique guest IDs, got %d", totalIDs, len(seen))
	}
}
