package registry

import "testing"

func TestResourceTopicsTargetKeyAndAllWithinSiteAndDatabase(t *testing.T) {
	topics := NewResourceTopics()
	removeProjectA := topics.Register(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example", Key: "id:1"}, "/stream-a")
	removeProjectB := topics.Register(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example", Key: "id:1"}, "/stream-b")
	removeOtherID := topics.Register(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example", Key: "id:2"}, "/stream-c")
	removeOtherSite := topics.Register(ResourceTopicKey{Resource: "project", Database: "primary", Site: "other.example", Key: "id:1"}, "/stream-a")
	removeOtherDB := topics.Register(ResourceTopicKey{Resource: "project", Database: "local", Site: "api.example", Key: "id:1"}, "/stream-a")
	defer removeProjectA()
	defer removeProjectB()
	defer removeOtherID()
	defer removeOtherSite()
	defer removeOtherDB()

	if got := topics.Paths(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example", Key: "id:1"}, false); len(got) != 2 {
		t.Fatalf("target paths=%v want 2", got)
	}
	if got := topics.Paths(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example"}, true); len(got) != 3 {
		t.Fatalf("all paths=%v want 3", got)
	}
	removeProjectA()
	if got := topics.Paths(ResourceTopicKey{Resource: "project", Database: "primary", Site: "api.example", Key: "id:1"}, false); len(got) != 1 || got[0] != "/stream-b" {
		t.Fatalf("paths after unregister=%v", got)
	}
}
