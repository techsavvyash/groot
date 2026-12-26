// Command native checks the real Go loader against the shared fixture stream.
package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/techsavvyash/groot/runtimes/go/config"
)

type scenario struct {
	Dir      string
	Env      map[string]string
	External map[string]string
	Key      string
}

func main() {
	schema := config.Group("payments",
		config.Int64("max_amount", config.Default(int64(10)), config.Min(1), config.Aliases("previous_amount"), config.Reloadable()),
		config.Bool("enabled", config.Default(true), config.Reloadable()),
		config.Provider[any]("storage.provider", config.Values("memory", "postgres"), config.Default("memory")))
	database := config.Group("postgres",
		config.Int("max_connections", config.Default(5), config.Min(1)),
		config.Secret("dsn", config.RequiredWhen("payments.storage.provider", "postgres")))
	definitions := append(schema.Definitions(), database.Definitions()...)
	var cases []scenario
	if err := json.NewDecoder(os.Stdin).Decode(&cases); err != nil {
		panic(err)
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, row := range cases {
		opts := config.Options{Dir: row.Dir, Strict: true, LookupEnv: func(k string) (string, bool) { v, ok := row.Env[k]; return v, ok }}
		if row.External != nil {
			opts.External = []config.ExternalProvider{config.ExternalFunc(func(context.Context) (map[string]any, error) {
				result := map[string]any{}
				for k, v := range row.External {
					result[k] = v
				}
				return result, nil
			})}
		}
		store, err := config.Load(context.Background(), definitions, opts)
		if err != nil {
			if err := encoder.Encode(map[string]string{"error": err.Error()}); err != nil {
				panic(err)
			}
			continue
		}
		snapshot := store.Snapshot()
		result, ok := snapshot.Explain(row.Key)
		if !ok {
			panic("undefined fixture key")
		}
		if err := encoder.Encode(result); err != nil {
			panic(err)
		}
	}
}
