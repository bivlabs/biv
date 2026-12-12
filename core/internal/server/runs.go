package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	var request core.Request
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	if err := stampRequest(r, &request); err != nil {
		writeError(w, err)
		return
	}
	request, err := core.ParseRequest(request)
	if err != nil {
		writeError(w, err)
		return
	}
	release, err := s.admitClient(r, request, func() bool {
		for _, run := range s.Engine.List() {
			if run.Request.RequestID == request.RequestID {
				return true
			}
		}
		return false
	})
	if err != nil {
		writeError(w, err)
		return
	}
	run, err := s.Engine.SubmitWithWorkAccess(r.Context(), request, s.workAccess(r))
	release()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	run, _, err := s.Engine.Status(core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.Cancel(core.RunID(r.PathValue("id"))); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct{}{})
}

func (s *Server) steer(w http.ResponseWriter, r *http.Request) {
	var instruction core.Instruction
	if err := decodeBody(w, r, &instruction); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.Steer(r.Context(), core.RunID(r.PathValue("id")), instruction)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	var cursor uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, core.ErrInvalid)
			return
		}
		cursor = value
	}
	id := core.RunID(r.PathValue("id"))
	run, events, changed, err := s.Engine.EventBatch(id, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	if cursor > run.Sequence {
		writeError(w, core.ErrInvalid)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	for {
		for _, event := range events {
			if err := encoder.Encode(event); err != nil {
				return
			}
			cursor = event.Sequence
		}
		if err := controller.Flush(); err != nil {
			return
		}
		if cursor >= run.Sequence {
			if run.State != core.Running {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-changed:
			}
		} else if r.Context().Err() != nil {
			return
		}
		run, events, changed, err = s.Engine.EventBatch(id, cursor)
		if err != nil {
			return
		}
	}
}

func decodeBody[T any](w http.ResponseWriter, r *http.Request, target *T) error {
	return decodeBodyLimit(w, r, target, 8<<20)
}

func decodeBodyLimit[T any](w http.ResponseWriter, r *http.Request, target *T, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.Join(core.ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return core.ErrInvalid
	}
	if holdsRefusedField(reflect.ValueOf(target)) {
		return fmt.Errorf("%w: unknown field \"tool_mask\", \"tools_off\" or \"from\"", core.ErrInvalid)
	}
	return authorizeBody(r, target)
}

func holdsRefusedField(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return false
		}
		if fork, ok := v.Interface().(*core.ForkReference); ok && fork.From != "" {
			return true
		}
		return v.Type() == reflect.TypeFor[*core.ToolMask]() || v.Type() == reflect.TypeFor[*core.ToolsOff]() ||
			v.Type() == reflect.TypeFor[*core.OnceInstruction]() || holdsRefusedField(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() && holdsRefusedField(v.Field(i)) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return false
		}
		for i := range v.Len() {
			if holdsRefusedField(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			if holdsRefusedField(iter.Value()) {
				return true
			}
		}
	}
	return false
}
