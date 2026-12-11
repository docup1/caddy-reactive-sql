package database

import db "github.com/docup1/caddy-reactive-sql/internal/database"

type Config = db.Config

var Open = db.Open
var RewriteIdentifiers = db.RewriteIdentifiers
var RewriteNamedParameters = db.RewriteNamedParameters
