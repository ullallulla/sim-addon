package protocol

import "encoding/json"

type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

type Error struct {
	Code    string  `json:"code"`
	Message string  `json:"message"`
	Issues  []Issue `json:"issues,omitempty"`
}

func (e *Error) Error() string { return e.Message }

type ErrorResponse struct {
	Error *Error `json:"error"`
}

func WriteError(encoder *json.Encoder, err *Error) error {
	return encoder.Encode(ErrorResponse{Error: err})
}
