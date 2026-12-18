package fetch

import (
	"context"
	"fmt"

	"anime-tracker/internal/db"
)

// PlanBatch resolves what each of urls would be saved as. Episodes are
// numbered explicitly — the first URL's number (req.Episode, or the next
// untracked one), then +1 each — so a batch doesn't depend on the database
// having caught up between downloads.
func PlanBatch(ctx context.Context, store *db.Store, libraryRoot string, req Request, urls []string) ([]Plan, error) {
	if len(urls) == 0 {
		return nil, fmt.Errorf("no URLs given")
	}
	first := req
	first.URL = urls[0]
	base, err := Resolve(ctx, store, libraryRoot, first)
	if err != nil {
		return nil, err
	}
	plans := make([]Plan, len(urls))
	for i, u := range urls {
		r := req
		r.URL, r.Episode, r.Mask = u, base.Episode+i, base.Mask
		if plans[i], err = Resolve(ctx, store, libraryRoot, r); err != nil {
			return nil, err
		}
	}
	return plans, nil
}

// BatchEvent reports a batch's progress. Index is the URL's position (0-based).
// Exactly one of the following holds: neither Progress nor Result is set
// (the item just started), Progress is set (bytes moved), or Result is set
// (the item finished and was recorded).
type BatchEvent struct {
	Index, Total int
	FileName     string
	Progress     *Progress
	Result       *Result
}

// RunBatch downloads urls one after another as consecutive episodes (see
// PlanBatch), stopping at the first failure. It returns the results of the
// downloads that completed, even alongside an error.
func RunBatch(ctx context.Context, store *db.Store, libraryRoot string, req Request, urls []string, onEvent func(BatchEvent)) ([]Result, error) {
	plans, err := PlanBatch(ctx, store, libraryRoot, req, urls)
	if err != nil {
		return nil, err
	}
	emit := func(ev BatchEvent) {
		if onEvent != nil {
			onEvent(ev)
		}
	}

	var results []Result
	for i, u := range urls {
		p := plans[i]
		emit(BatchEvent{Index: i, Total: len(urls), FileName: p.FileName})
		r := req
		r.URL, r.Episode, r.Mask = u, p.Episode, p.Mask
		res, err := Run(ctx, store, libraryRoot, r, func(pr Progress) {
			emit(BatchEvent{Index: i, Total: len(urls), FileName: p.FileName, Progress: &pr})
		})
		if err != nil {
			return results, fmt.Errorf("%s: %w", p.FileName, err)
		}
		results = append(results, res)
		emit(BatchEvent{Index: i, Total: len(urls), FileName: p.FileName, Result: &res})
	}
	return results, nil
}
