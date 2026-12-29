package feature

import (
	"example.com/books-go/internal/invoices/adapters/outbound/memory"
	postgres "example.com/books-go/internal/invoices/adapters/outbound/postgres"
	"example.com/books-go/internal/invoices/ports/outbound"
	groot "github.com/techsavvyash/groot/runtimes/go"
	c "github.com/techsavvyash/groot/runtimes/go/config"
)

var grootCatalogFamilyChoice = c.Provider[outbound.PlanStore]("catalog.provider", c.Values("memory", "postgres"), c.Default("memory"))

var grootCatalogFamily = groot.Family("catalog").As(
	groot.Port[outbound.PlanStore](),
).Providers(
	groot.Provide(memory.NewMemory).Named("memory"),
	groot.Provide(postgres.NewPostgres).Named("postgres").Config(postgres.Config),
).Select(grootCatalogFamilyChoice)
