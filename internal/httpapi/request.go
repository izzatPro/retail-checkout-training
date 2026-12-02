package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"

	"example.com/retail-checkout-service/internal/domain"
)

const maxBodyBytes = 1 << 20 // 1 MiB — с запасом для чека на 100 строк

// decodeJSON строго декодирует тело запроса: только application/json,
// без неизвестных полей, ровно один JSON-объект, суммы — только целые числа.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || mt != "application/json" {
			return domain.NewValidationError("body", "Content-Type must be application/json")
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return describeJSONError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return domain.NewValidationError("body", "must contain a single JSON object")
	}
	return nil
}

// decodeJSONElement строго декодирует один элемент массива из уже прочитанного
// тела запроса. Ошибки получают путь к полю с индексом элемента, например
// "payments[1].amount_uzs" (encoding/json индекс массива в путь не включает).
func decodeJSONElement(raw json.RawMessage, dst any, path string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		ve, ok := errors.AsType[*domain.ValidationError](describeJSONError(err))
		if !ok {
			return domain.NewValidationError(path, err.Error())
		}
		field := path
		if ve.Field != "" && ve.Field != "body" {
			field = path + "." + ve.Field
		}
		return domain.NewValidationError(field, ve.Message)
	}
	return nil
}

func describeJSONError(err error) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return domain.NewValidationError("body", fmt.Sprintf("malformed JSON at offset %d", se.Offset))
	}
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return domain.NewValidationError(te.Field, fmt.Sprintf("must be of type %s", te.Type.String()))
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return domain.NewValidationError("body", "request body is too large")
	}
	switch {
	case errors.Is(err, io.EOF):
		return domain.NewValidationError("body", "must not be empty")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return domain.NewValidationError("body", "malformed JSON")
	}
	// json: unknown field "..."
	return domain.NewValidationError("body", err.Error())
}

func pathID(r *http.Request, name, field string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, domain.NewValidationError(field, "must be a positive integer")
	}
	return id, nil
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func pathUUID(r *http.Request, name, field string) (string, error) {
	v := r.PathValue(name)
	if !uuidRe.MatchString(v) {
		return "", domain.NewValidationError(field, "must be a valid UUID")
	}
	return v, nil
}

func queryInt(r *http.Request, name string, def int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, domain.NewValidationError(name, "must be an integer")
	}
	return v, nil
}
