package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"regexp"
	"strconv"

	"example.com/retail-checkout-service/internal/domain"
)

const maxBodyBytes = 1 << 20 // 1 MiB — с запасом для чека на 100 строк

// decodeJSON строго декодирует тело запроса: без неизвестных полей, ровно
// один JSON-объект, суммы — только целые числа.
//
// Content-Type, если он передан, должен быть application/json. Запрос без
// Content-Type принимается: так было с первой версии API, и отказ в нём
// сломал бы существующих клиентов (см. правило совместимости /api/v1).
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
// "payments[1].amount_uzs": элемент декодируется отдельно, поэтому
// encoding/json не знает его индекса.
func decodeJSONElement(raw json.RawMessage, dst any, path string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		ve := describeJSONError(err)
		field := path
		if ve.Field != "" && ve.Field != "body" {
			field = path + "." + ve.Field
		}
		return domain.NewValidationError(field, ve.Message)
	}
	return nil
}

// describeJSONError превращает ошибку encoding/json в ошибку валидации
// в терминах публичного API: путь к полю в формате "items[0].quantity"
// (как у ошибок сервиса) и JSON-тип вместо имени Go-типа.
func describeJSONError(err error) *domain.ValidationError {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &domain.ValidationError{Field: "body", Message: fmt.Sprintf("malformed JSON at offset %d", se.Offset)}
	}
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		if te.Field == "" {
			// Тело целиком не того типа, например массив вместо объекта.
			return &domain.ValidationError{Field: "body", Message: "must be a JSON " + jsonTypeName(te.Type)}
		}
		return &domain.ValidationError{Field: apiFieldPath(te.Field), Message: "must be of type " + jsonTypeName(te.Type)}
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return &domain.ValidationError{Field: "body", Message: "request body is too large"}
	}
	switch {
	case errors.Is(err, io.EOF):
		return &domain.ValidationError{Field: "body", Message: "must not be empty"}
	case errors.Is(err, io.ErrUnexpectedEOF):
		return &domain.ValidationError{Field: "body", Message: "malformed JSON"}
	}
	// json: unknown field "..."
	return &domain.ValidationError{Field: "body", Message: err.Error()}
}

var arrayIndexRe = regexp.MustCompile(`\.(\d+)`)

// apiFieldPath переводит путь encoding/json ("items.0.quantity")
// в формат публичного API ("items[0].quantity").
func apiFieldPath(field string) string {
	return arrayIndexRe.ReplaceAllString(field, "[$1]")
}

// jsonTypeName возвращает имя JSON-типа, которым представлен Go-тип,
// чтобы не раскрывать клиенту внутренние имена типов.
func jsonTypeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice, reflect.Array:
		return "array"
	default:
		return "object"
	}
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
