package server

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// DecodeOriginConfig requires exact, unique field names. In particular a
// second endpoint declaration must not override a disabled first declaration.
func DecodeOriginConfig(data []byte, private PrivateConfig) (OriginConfig, error) {
	var cfg OriginConfig
	if len(data) > 4096 || !utf8.Valid(data) {
		return cfg, ErrOrigin
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	begin, err := dec.Token()
	if err != nil || begin != json.Delim('{') {
		return cfg, ErrOrigin
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return OriginConfig{}, ErrOrigin
		}
		var ep **OriginEndpoint
		switch key {
		case "web":
			ep = &cfg.Web
		case "telemetry":
			ep = &cfg.Telemetry
		default:
			return OriginConfig{}, ErrOrigin
		}
		if *ep != nil {
			return OriginConfig{}, ErrOrigin
		}
		start, err := dec.Token()
		if err != nil || start != json.Delim('{') {
			return OriginConfig{}, ErrOrigin
		}
		v := &OriginEndpoint{}
		fields := map[string]any{"host": &v.Host, "interface": &v.Interface, "listen": &v.Listen, "connector": &v.Connector}
		for dec.More() {
			k, err := dec.Token()
			name, ok := k.(string)
			if err != nil || !ok || fields[name] == nil || dec.Decode(fields[name]) != nil {
				return OriginConfig{}, ErrOrigin
			}
			delete(fields, name)
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') || len(fields) != 0 {
			return OriginConfig{}, ErrOrigin
		}
		*ep = v
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || dec.Decode(new(json.RawMessage)) != io.EOF || cfg.Validate(private) != nil {
		return OriginConfig{}, ErrOrigin
	}
	return cfg, nil
}
