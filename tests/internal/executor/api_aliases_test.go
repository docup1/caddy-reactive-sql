package executor

import sqlx "github.com/docup1/caddy-reactive-sql/internal/executor"

type Result = sqlx.Result
type Runner = sqlx.Runner

var Execute = sqlx.Execute
var IsRetryableError = sqlx.IsRetryableError
var RunWithRetries = sqlx.RunWithRetries
