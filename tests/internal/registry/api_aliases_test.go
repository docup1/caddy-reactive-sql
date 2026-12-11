package registry

import sqlregistry "github.com/docup1/caddy-reactive-sql/internal/registry"

type EndpointLimits = sqlregistry.EndpointLimits
type Event = sqlregistry.Event
type Options = sqlregistry.Options
type RefreshFunc = sqlregistry.RefreshFunc
type ResourceTopicKey = sqlregistry.ResourceTopicKey
type Subscription = sqlregistry.Subscription

var ErrLimit = sqlregistry.ErrLimit
var New = sqlregistry.New
var NewGenerationSet = sqlregistry.NewGenerationSet
var NewResourceTopics = sqlregistry.NewResourceTopics
