package ir

import "github.com/techsavvyash/groot/internal/irjson"

// Decode reads and validates a closed IR 1.0 document.
func Decode(data []byte) (Application, error) {
	var app Application
	if err := irjson.Decode(data, &app); err != nil {
		return Application{}, err
	}
	if err := app.Validate(); err != nil {
		return Application{}, err
	}
	return app, nil
}
