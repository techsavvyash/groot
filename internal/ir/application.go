// Package ir defines the portable, versioned provider graph emitted by inspect.
package ir

const Version = "1.0"

type Application struct {
	Version  string   `json:"irVersion"`
	Language string   `json:"language"`
	Modules  []Module `json:"modules"`
}
type Module struct {
	ID        string     `json:"id"`
	Providers []Provider `json:"providers"`
}
type Provider struct {
	ID          string   `json:"id"`
	Constructor string   `json:"constructor"`
	Scope       string   `json:"scope"`
	Ports       []string `json:"ports"`
	Source      Location `json:"source"`
}
type Location struct {
	File string `json:"file"`
	Line int    `json:"line"`
}
