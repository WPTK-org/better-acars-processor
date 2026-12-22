package main

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// Ack is the `ack` field: "true", "false" or the letter acknowledged.
type Ack string

// UnmarshalJSON accepts true, false or text.
func (a *Ack) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch value := v.(type) {
	case nil:
		*a = ""
	case string:
		*a = Ack(value)
	case bool:
		*a = Ack(strconv.FormatBool(value))
	case float64:
		*a = Ack(b)
	default:
		return errors.New("ack is not true, false or text")
	}
	return nil
}

// Scan reads a stored value. v2.0.3 stored false and true as 0 and 1.
func (a *Ack) Scan(v any) error {
	var s string
	switch value := v.(type) {
	case nil:
	case string:
		s = value
	case []byte:
		s = string(value)
	case bool:
		s = strconv.FormatBool(value)
	case int64:
		s = strconv.FormatInt(value, 10)
	case float64:
		s = strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return fmt.Errorf("cannot read %T as ack", v)
	}
	switch s {
	case "0":
		s = "false"
	case "1":
		s = "true"
	}
	*a = Ack(s)
	return nil
}

// Value stores the text.
func (a Ack) Value() (driver.Value, error) {
	return string(a), nil
}
