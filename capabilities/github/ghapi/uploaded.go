package ghapi

import (
	"maps"
	"slices"
	"strings"
	"sync"
)

// uploadedBlobs remembers the blobs each repository was sent for a commit not yet created, so a commit whose call ran out of time waiting on the pace sends none of them again when it runs again.
var uploadedBlobs = blobMemory{shas: map[blobRepo]map[string]bool{}, sentAgain: map[blobRepo]bool{}, waits: map[blobCommit]int{}}

const maxTreeWaits = 2

type blobRepo struct{ base, repo string }

// blobCommit names a commit by the paths it changes, since its content may differ on every run.
type blobCommit struct {
	blobRepo
	paths string
}

func (c *Client) blobCommit(repo string, changes map[string]*string) blobCommit {
	return blobCommit{blobRepo{c.Base, repo}, strings.Join(slices.Sorted(maps.Keys(changes)), "\x00")}
}

type blobMemory struct {
	mu        sync.Mutex
	shas      map[blobRepo]map[string]bool
	sentAgain map[blobRepo]bool
	waits     map[blobCommit]int
}

func (m *blobMemory) has(at blobRepo, sha string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shas[at][sha]
}

func (m *blobMemory) add(at blobRepo, sha string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shas[at] == nil {
		m.shas[at] = map[string]bool{}
	}
	m.shas[at][sha] = true
}

// sendAgain drops what at was sent so its blobs go up once more, and is false when they already went up again since forget last ran for at, so a tree GitHub refuses for good is reported rather than rebuilt on every run.
func (m *blobMemory) sendAgain(at blobRepo) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sentAgain[at] {
		return false
	}
	delete(m.shas, at)
	m.sentAgain[at] = true
	return true
}

// mayWait is true maxTreeWaits times until forget next runs for commit, so a commit GitHub refuses on every run ends refused whatever else lands on its repository.
func (m *blobMemory) mayWait(commit blobCommit) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.waits[commit] == maxTreeWaits {
		return false
	}
	m.waits[commit]++
	return true
}

// forget drops what commit's repository was sent once GitHub creates commit, answers the parent's own tree or refuses its tree for good, since the first two hold those blobs and a refused tree may name a blob GitHub no longer keeps.
func (m *blobMemory) forget(commit blobCommit) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.shas, commit.blobRepo)
	delete(m.sentAgain, commit.blobRepo)
	delete(m.waits, commit)
}
