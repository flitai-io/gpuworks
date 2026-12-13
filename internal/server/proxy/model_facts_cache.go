package proxy

import (
	"encoding/json"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/proxy/plane"
)

// modelFactMaxAge bounds how long a model's declared facts are served without
// reading them again, should a write ever change them without announcing a
// model change.
const modelFactMaxAge = 30 * time.Second

// modelFact is what one model row declares about itself. Either fact can be
// unknown: a model registered from a repository without a config.json carries
// no context length, and one whose declarations were never filled in carries
// no modalities, in which case its engine decides what it takes.
type modelFact struct {
	supported     []string
	contextLength int64
}

// modelFacts caches each model's declared facts for the chat input check and
// for GET /v1/models, so a chat request reads neither its deployment nor its
// model. The cache holds while the model topic's bus generation stands (an
// edit of a model's declarations announces one); any model change empties it.
type modelFacts struct {
	store plane.Source
	now   func() time.Time
	mu    sync.Mutex
	gen   uint64
	byID  map[uint]modelFactEntry
}

type modelFactEntry struct {
	fact modelFact
	at   time.Time
}

func (m *modelFacts) clock() time.Time {
	if m.now == nil {
		return time.Now()
	}
	return m.now()
}

// forModel is what model modelID declares; what it does not declare stays
// zero, and a model that cannot be read reports an error and no facts.
func (m *modelFacts) forModel(modelID uint) (modelFact, error) {
	gen := uint64(0)
	cacheable := m.store != nil && m.store.Announces()
	if cacheable {
		gen = m.store.Generation(plane.TopicModel)
	}
	now := m.clock()
	if cacheable {
		m.mu.Lock()
		if m.gen != gen {
			m.gen, m.byID = gen, nil
		}
		if e, ok := m.byID[modelID]; ok && now.Sub(e.at) < modelFactMaxAge {
			m.mu.Unlock()
			return e.fact, nil
		}
		m.mu.Unlock()
	}
	model, err := m.store.GetModel(modelID)
	if err != nil {
		return modelFact{}, err
	}
	var supported []string
	if json.Unmarshal([]byte(model.InputModalities), &supported) != nil || len(supported) == 0 {
		supported = nil
	}
	fact := modelFact{supported: supported, contextLength: model.ContextLength}
	if cacheable {
		m.mu.Lock()
		if m.gen == gen {
			if m.byID == nil {
				m.byID = map[uint]modelFactEntry{}
			}
			m.byID[modelID] = modelFactEntry{fact: fact, at: now}
		}
		m.mu.Unlock()
	}
	return fact, nil
}
