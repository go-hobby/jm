package migrations

import (
	"reflect"
	"strings"
	"testing"
)

func TestEveryCreatedSchemaColumnHasComment(t *testing.T) {
	models := append(dataSafeSchemaModels(), &schemaMigrationRecord{})
	for _, model := range models {
		table := tableNameOfModel(t, model)
		comments, ok := schemaColumnComments[table]
		if !ok {
			t.Fatalf("table %s has no column comment mapping", table)
		}
		value := reflect.TypeOf(model).Elem()
		seen := make(map[string]bool)
		for index := 0; index < value.NumField(); index++ {
			field := value.Field(index)
			column := ""
			for _, part := range strings.Split(field.Tag.Get("gorm"), ";") {
				if strings.HasPrefix(part, "column:") {
					column = strings.TrimPrefix(part, "column:")
					break
				}
			}
			if column == "" {
				column = field.Name
			}
			seen[column] = true
			if strings.TrimSpace(comments[column]) == "" {
				t.Errorf("%s.%s has no comment", table, column)
			}
		}
		for column := range comments {
			if !seen[column] {
				t.Errorf("comment map contains unknown column %s.%s", table, column)
			}
		}
	}
}

func tableNameOfModel(t *testing.T, model any) string {
	t.Helper()
	namer, ok := model.(interface{ TableName() string })
	if !ok {
		t.Fatalf("%T does not implement TableName", model)
	}
	return namer.TableName()
}
