package jobposting

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

func parseIdentifier(data json.RawMessage) (string, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return "", nil
	}
	if data[0] == '{' {
		var property struct {
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(data, &property); err != nil {
			return "", err
		}
		data = bytes.TrimSpace(property.Value)
		if len(data) == 0 || bytes.Equal(data, []byte("null")) {
			return "", errors.New("PropertyValue needs an inline value")
		}
	}
	if data[0] == '"' {
		var value string
		err := json.Unmarshal(data, &value)
		return value, err
	}
	var value json.Number
	if err := json.Unmarshal(data, &value); err != nil {
		return "", errors.New("expected text, a number or an inline PropertyValue")
	}
	return value.String(), nil
}

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

func parseSalary(data json.RawMessage) (*Salary, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, nil
	}
	var amount struct {
		Currency string `json:"currency"`
		Value    struct {
			Minimum *float64 `json:"minValue"`
			Maximum *float64 `json:"maxValue"`
			Exact   *float64 `json:"value"`
			Unit    string   `json:"unitText"`
		} `json:"value"`
	}
	if err := json.Unmarshal(data, &amount); err != nil {
		return nil, fmt.Errorf("expected a MonetaryAmount with a QuantitativeValue: %w", err)
	}
	salary := &Salary{Currency: amount.Currency, MinimumAmount: amount.Value.Minimum,
		MaximumAmount: amount.Value.Maximum, Unit: amount.Value.Unit}
	if amount.Value.Exact != nil {
		if salary.MinimumAmount != nil || salary.MaximumAmount != nil {
			return nil, errors.New("value cannot be combined with minValue or maxValue")
		}
		salary.MinimumAmount, salary.MaximumAmount = amount.Value.Exact, amount.Value.Exact
	}
	if !currencyPattern.MatchString(salary.Currency) {
		return nil, errors.New("currency must be a three-letter uppercase code")
	}
	switch salary.Unit {
	case "HOUR", "DAY", "WEEK", "MONTH", "YEAR":
	default:
		return nil, errors.New("unitText must be HOUR, DAY, WEEK, MONTH or YEAR")
	}
	if salary.MinimumAmount == nil && salary.MaximumAmount == nil {
		return nil, errors.New("value, minValue or maxValue is required")
	}
	for _, value := range []*float64{salary.MinimumAmount, salary.MaximumAmount} {
		if value != nil && *value < 0 {
			return nil, errors.New("amount must not be negative")
		}
	}
	if salary.MinimumAmount != nil && salary.MaximumAmount != nil && *salary.MaximumAmount < *salary.MinimumAmount {
		return nil, errors.New("maxValue must not be less than minValue")
	}
	return salary, nil
}
