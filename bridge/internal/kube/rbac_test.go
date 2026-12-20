package kube

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"gopkg.in/yaml.v3"
)

type rbacRule struct {
	APIGroups []string `yaml:"apiGroups"`
	Resources []string `yaml:"resources"`
	Verbs     []string `yaml:"verbs"`
}

type rbacDocument struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"metadata"`
	Rules   []rbacRule `yaml:"rules"`
	RoleRef struct {
		Kind string `yaml:"kind"`
		Name string `yaml:"name"`
	} `yaml:"roleRef"`
	Subjects []struct {
		Kind      string `yaml:"kind"`
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"subjects"`
}

func readRBACDocuments(t *testing.T) []rbacDocument {
	t.Helper()
	path := filepath.Join("..", "..", "..", "deploy", "rbac", "observe.yaml")
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer file.Close()

	var documents []rbacDocument
	decoder := yaml.NewDecoder(file)
	for {
		var document rbacDocument
		if err := decoder.Decode(&document); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode %s: %v", path, err)
		}
		if document.Kind != "" {
			documents = append(documents, document)
		}
	}
	return documents
}

func TestObserveRBACGrantsOnlyGetListWatch(t *testing.T) {
	documents := readRBACDocuments(t)
	var role *rbacDocument
	for i := range documents {
		if documents[i].Kind == "ClusterRole" && documents[i].Metadata.Name == "kubetorio-observe" {
			role = &documents[i]
		}
	}
	if role == nil {
		t.Fatal("deploy/rbac/observe.yaml has no kubetorio-observe ClusterRole")
	}

	want := map[string][]string{
		"":      {"namespaces", "nodes", "pods"},
		"apps":  {"daemonsets", "deployments", "replicasets", "statefulsets"},
		"batch": {"cronjobs", "jobs"},
	}
	got := make(map[string][]string)
	for _, rule := range role.Rules {
		if !reflect.DeepEqual(rule.Verbs, []string{"get", "list", "watch"}) {
			t.Errorf("rule %v verbs = %v, want [get list watch]", rule.Resources, rule.Verbs)
		}
		for _, resource := range rule.Resources {
			if resource == "secrets" || resource == "*" {
				t.Errorf("observe role must not grant %q", resource)
			}
		}
		for _, group := range rule.APIGroups {
			got[group] = append(got[group], rule.Resources...)
		}
	}
	for group := range got {
		sort.Strings(got[group])
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("observe resources = %v, want %v", got, want)
	}
}

func TestObserveRBACBindsBridgeServiceAccount(t *testing.T) {
	documents := readRBACDocuments(t)
	var serviceAccount, binding *rbacDocument
	for i := range documents {
		document := &documents[i]
		switch document.Kind {
		case "ServiceAccount":
			serviceAccount = document
		case "ClusterRoleBinding":
			binding = document
		}
	}
	if serviceAccount == nil || serviceAccount.Metadata.Name != "kubetorio-bridge" {
		t.Fatal("observe manifest has no kubetorio-bridge ServiceAccount")
	}
	if binding == nil {
		t.Fatal("observe manifest has no ClusterRoleBinding")
	}
	if binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != "kubetorio-observe" {
		t.Fatalf("binding roleRef = %#v", binding.RoleRef)
	}
	if len(binding.Subjects) != 1 ||
		binding.Subjects[0].Kind != "ServiceAccount" ||
		binding.Subjects[0].Name != serviceAccount.Metadata.Name ||
		binding.Subjects[0].Namespace != serviceAccount.Metadata.Namespace {
		t.Fatalf("binding subjects = %#v", binding.Subjects)
	}
}
