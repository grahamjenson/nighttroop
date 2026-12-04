package utils

import (
	"encoding/json"
)

/////
// MAPs
/////

func ConvertViaJSON[F any, T any](src F, dst *T) error {
	b, err := json.Marshal(src)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, dst)
}

func ToMap[T any](src *T) (map[string]any, error) {
	b, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	err = json.Unmarshal(b, &m)
	return m, err
}
