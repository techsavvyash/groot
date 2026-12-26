package inventory

import (
	"context"
	"database/sql"
)

type PostgresReader struct{ DB *sql.DB }

func (r PostgresReader) List(ctx context.Context, workspace string, query Criteria) ([]Stock, error) {
	table := "inventory_stock"
	if query.Mode == "projected" {
		table = "inventory_projection"
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT sku, available, version FROM `+table+`
		WHERE workspace=$1 AND left(sku,length($2))=$2 AND sku COLLATE "C">$3
		ORDER BY sku COLLATE "C" LIMIT $4`, workspace, query.Prefix, query.After, query.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Stock
	for rows.Next() {
		row := Stock{Workspace: workspace}
		if err := rows.Scan(&row.SKU, &row.Available, &row.Version); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
