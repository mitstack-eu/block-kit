package ghapi

import "sync"

// uploadedBlobs remembers the blobs each repository was sent for a commit not yet created, so a commit whose call ran out of time waiting on the pace sends none of them again when it runs again.
var uploadedBlobs = blobMemory{shas: map[blobRepo]map[string]bool{}}

type blobRepo struct{ base, repo string }

type blobMemory struct {
	mu   sync.Mutex
	shas map[blobRepo]map[string]bool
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

// forget drops what at was sent once GitHub creates its commit or refuses its tree, since a created commit's tree holds those blobs and a refused tree may name a blob GitHub no longer keeps.
func (m *blobMemory) forget(at blobRepo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.shas, at)
}
