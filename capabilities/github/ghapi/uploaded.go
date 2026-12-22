package ghapi

import "sync"

// uploadedBlobs remembers the blobs each repository was sent for a commit not yet created, so a commit whose call ran out of time waiting on the pace sends none of them again when it runs again.
var uploadedBlobs = blobMemory{shas: map[blobRepo]map[string]bool{}, sentAgain: map[blobRepo]bool{}}

type blobRepo struct{ base, repo string }

type blobMemory struct {
	mu        sync.Mutex
	shas      map[blobRepo]map[string]bool
	sentAgain map[blobRepo]bool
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

// sendAgain drops what at was sent so its blobs go up once more, and is false when they already went up again since GitHub last created a commit or refused a tree, so a tree GitHub refuses for good is reported rather than rebuilt on every run.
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

// forget drops what at was sent once GitHub creates its commit, answers the parent's own tree or refuses its tree, since the first two hold those blobs and a refused tree may name a blob GitHub no longer keeps.
func (m *blobMemory) forget(at blobRepo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.shas, at)
	delete(m.sentAgain, at)
}
