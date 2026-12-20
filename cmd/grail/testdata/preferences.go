package domain

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
)

// Keep unknown keys as raw JSON so editing gift wrapping never rounds a
// large number stored by another version of the shop.
type Preferences map[string]jsontext.Value

func (o OrderPreference) Preferences() (Preferences, error) {
	var values Preferences
	if o.Settings != nil {
		if err := json.Unmarshal([]byte(*o.Settings), &values); err != nil {
			return nil, err
		}
	}
	return values, nil
}

func (p Preferences) flag(key string) (*bool, error) {
	raw, ok := p[key]
	if !ok {
		return nil, nil
	}
	var flag *bool
	if err := json.Unmarshal(raw, &flag); err != nil {
		return nil, err
	}
	return flag, nil
}

func (p Preferences) Gift() (*bool, error)    { return p.flag("gift") }
func (p Preferences) Receipt() (*bool, error) { return p.flag("receipt") }

func (p *Preferences) SetGift(value *bool) error    { return p.set("gift", value) }
func (p *Preferences) SetReceipt(value *bool) error { return p.set("receipt", value) }

func (p *Preferences) set(key string, value *bool) error {
	old, err := p.flag(key)
	if err != nil {
		return err
	}
	if *p == nil {
		*p = make(Preferences)
	}
	if old == nil && value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	(*p)[key] = raw
	return nil
}

// Apply a draft to its original row. Retain the original representation on
// reversion so JSONB whitespace differences cannot increment lock_version.
func (o OrderPreference) WithPreferences(p Preferences) (OrderPreference, error) {
	original, err := o.Preferences()
	if err != nil {
		return o, err
	}
	if reflect.DeepEqual(original, p) {
		return o, nil
	}
	if p == nil {
		o.Settings = nil
	} else {
		after, err := json.Marshal(p)
		if err != nil {
			return o, err
		}
		o.Settings = new(jsontext.Value(after))
	}
	return o, nil
}
