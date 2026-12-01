package postgres

import (
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"superknowledge/internal/kb"
)

type Knowledge struct{ Pool *pgxpool.Pool }

func scopeArgs(s kb.Scope) pgx.NamedArgs {
	return pgx.NamedArgs{
		"tenant": s.Tenant, "libraries": s.Libraries,
		"documents": nonNil(s.Documents), "tags": nonNil(s.Tags),
	}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func vectorLiteral(vector []float32) string {
	var buffer strings.Builder
	buffer.WriteByte('[')
	for i, value := range vector {
		if i != 0 {
			buffer.WriteByte(',')
		}
		buffer.WriteString(strconv.FormatFloat(float64(value), 'g', -1, 32))
	}
	buffer.WriteByte(']')
	return buffer.String()
}
