package api

import (
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// listBenchmarks answers GET /benchmarks: one dto.ListPage of the caller's
// tenant's runs, newest first (page 1 of 50 unless page or page_size say
// otherwise), filtered by state (run states, comma separated) and by q, a
// part of the run's name or its target's (a deployment's name, an external
// endpoint's address). The history of runs only
// grows and the console polls this list, so it is always a page: the store
// reads and counts by index unless q is given, and only the page's rows are
// turned into DTOs.
func (a *apiHandlers) listBenchmarks(w http.ResponseWriter, r *http.Request) {
	query, err := parseListQuery(r, benchmarkRunStates)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	filter := store.BenchmarkRunFilter{Search: query.search}
	for _, state := range benchmarkRunStates {
		if query.states[state] {
			filter.States = append(filter.States, state)
		}
	}
	runs, total, err := a.inTenant(r).BenchmarkRunPage(filter, query.offset(), query.pageSize)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	out, err := a.benchmarkDTOsContext(r.Context(), runs, false)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.ListPage[benchmarkDTO]{Items: a.benchmarkAnswers(r, out), Page: query.page, PageSize: query.pageSize, Total: int(total)})
}

// benchmarkRunStates are the states a run can be in, the values the list's
// state filter takes: the dictionary's statuses (GET /benchmarks/meta), held
// equal to them by TestBenchmarkListStatesAreTheDictionaryStatuses.
var benchmarkRunStates = []string{"queued", "pending", "running", "done", "failed", "canceled"}
