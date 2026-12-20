// Package controllers shares request handling across Campfire controllers.
package controllers

import (
	"context"
	"math"
	"mime/multipart"
	"net/url"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

// MessageFormLimit reserves space for multipart framing. Only browser uploads
// carry a caption.
func MessageFormLimit(limit chat.AttachmentLimit, caption int64) int64 {
	if limit == 0 {
		return math.MaxInt64
	}
	return int64(limit) + caption + (64 << 10)
}

type SaveDraft func(context.Context, chat.Draft) (web.Response, error)

func (save SaveDraft) WithFile(ctx context.Context, draft chat.Draft, part *multipart.FileHeader, limit chat.AttachmentLimit) (web.Response, error) {
	if limit > 0 && part.Size > int64(limit) {
		return AttachmentTooLarge(limit), nil
	}
	file, err := storage.OpenUpload(part)
	if err != nil {
		return nil, err
	}
	defer func() { report.Send(ctx, file.Close(), report.Options{Source: "campfire.attachment"}) }()
	draft.File = file
	draft.Limit = int64(limit)
	return save(ctx, draft)
}

func AttachmentTooLarge(limit chat.AttachmentLimit) web.Response {
	return web.RenderText("Attachment is larger than "+limit.Label(), 422)
}

func HistoryCursor(q url.Values, h *chat.History) bool {
	if q.Has("around") {
		value, err := params.Scalar[string](q["around"])
		if err != nil || q.Has("before") || q.Has("after") {
			return false
		}
		for token := range strings.SplitSeq(value, ",") {
			id, err := strconv.ParseInt(token, 10, 64)
			if err != nil || id <= 0 || len(h.Around) >= chat.HistoryPageSize {
				return false
			}
			h.Around = append(h.Around, id)
		}
		return true
	}
	if q.Has("before") {
		id, err := params.Scalar[int64](q["before"])
		h.Before = id
		return err == nil && id > 0 && !q.Has("after")
	}
	if q.Has("after") {
		id, err := params.Scalar[int64](q["after"])
		h.After = id
		return err == nil && id > 0
	}
	return true
}
