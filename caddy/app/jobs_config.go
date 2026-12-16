package app

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/config"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

var jobPlaceholder = regexp.MustCompile(`\{[A-Za-z_$][A-Za-z0-9_.$:-]*\}`)
var jobColumn = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (a *App) validateJobs() error {
	for name, job := range a.Jobs {
		if !runtime.ValidName(name) {
			return fmt.Errorf("invalid job name %q", name)
		}
		db, ok := a.Databases[job.Database]
		if !ok {
			return fmt.Errorf("job %q references unknown database %q", name, job.Database)
		}
		if job.Interval <= 0 || job.Timeout < 0 {
			return fmt.Errorf("job %q requires a positive interval and nonnegative timeout", name)
		}
		if jobPlaceholder.MatchString(job.Query) || strings.Contains(job.Query, "{{") || strings.Contains(job.Query, "{%") {
			return fmt.Errorf("job %q requires static SQL without placeholders", name)
		}
		if err := config.ValidateSQL(job.Query); err != nil {
			return fmt.Errorf("job %q: invalid SQL: %w", name, err)
		}
		if _, _, err := database.RewriteNamedParameters(job.Query, db.Driver, nil); err != nil {
			return fmt.Errorf("job %q requires SQL without parameters", name)
		}
		if len(job.Invalidate) == 0 {
			return fmt.Errorf("job %q requires an invalidation", name)
		}
		resources := make(map[string]bool)
		columns := make(map[string]string)
		for _, spec := range job.Invalidate {
			resource, ok := a.Resources[spec.Resource]
			if !ok || resources[spec.Resource] {
				return fmt.Errorf("job %q has unknown or duplicate resource %q", name, spec.Resource)
			}
			resources[spec.Resource] = true
			if len(spec.Keys) != len(resource.Keys) {
				return fmt.Errorf("job %q requires all keys for resource %q", name, spec.Resource)
			}
			for _, key := range resource.Keys {
				column := spec.Keys[key.Name]
				if !jobColumn.MatchString(column) {
					return fmt.Errorf("job %q requires a result column for key %q", name, key.Name)
				}
				if prior, exists := columns[column]; exists && prior != key.Type {
					return fmt.Errorf("job %q maps incompatible types to column %q", name, column)
				}
				columns[column] = key.Type
			}
		}
	}
	return nil
}

// jobResultModel makes SQL result conversion use the same rules as resource keys.
func (a *App) jobResultModel(name string, job runtime.JobDefinition) model.Model {
	result := model.Model{Name: name}
	seen := make(map[string]bool)
	for _, spec := range job.Invalidate {
		for _, key := range a.Resources[spec.Resource].Keys {
			column := spec.Keys[key.Name]
			if !seen[column] {
				result.Fields = append(result.Fields, model.Field{Name: column, Type: key.Type, Required: true})
				seen[column] = true
			}
		}
	}
	return result
}
