package v1alpha1

import (
	"fmt"
	"slices"
	"strings"
)

const serviceAccountUserPrefix = "system:serviceaccount:"

// AuthorizationSubject holds the subject attributes of an authorization request.
type AuthorizationSubject struct {
	User   string
	Groups []string
}

// serviceAccount returns `<namespace>/<name>` when the user is a service account.
func (s AuthorizationSubject) serviceAccount() (string, bool) {
	rest, ok := strings.CutPrefix(s.User, serviceAccountUserPrefix)
	if !ok {
		return "", false
	}
	namespace, name, ok := strings.Cut(rest, ":")
	if !ok || namespace == "" || name == "" || strings.Contains(name, ":") {
		return "", false
	}
	return namespace + "/" + name, true
}

// AuthorizationResourceAttributes holds the resource attributes of an authorization request.
type AuthorizationResourceAttributes struct {
	APIGroup    string
	APIVersion  string
	Resource    string
	Subresource string
	Namespace   string
	Name        string
	Verb        string
}

// AuthorizationNonResourceAttributes holds the non-resource attributes of an authorization request.
type AuthorizationNonResourceAttributes struct {
	Path string
	Verb string
}

// MatchesSubject reports whether ALL requirements match the subject. An empty list matches nothing.
func (s *AuthorizingPolicySpec) MatchesSubject(subject AuthorizationSubject) bool {
	if len(s.MatchSubjects) == 0 {
		return false
	}
	for i := range s.MatchSubjects {
		if !s.MatchSubjects[i].Matches(subject) {
			return false
		}
	}
	return true
}

func (r *SubjectSelectorRequirement) isWildcard() bool {
	return len(r.Values) == 1 && r.Values[0] == SubjectSelectorWildcard
}

// hasMisplacedWildcard reports whether the wildcard appears anywhere other than as the single value
// of an In requirement. CRD validation rejects that form, but Matches can be called on unvalidated values.
func (r *SubjectSelectorRequirement) hasMisplacedWildcard() bool {
	return slices.Contains(r.Values, SubjectSelectorWildcard) && (r.Operator != SubjectSelectorOpIn || !r.isWildcard())
}

// Matches reports whether the requirement matches the subject. Invalid requirements never match.
func (r *SubjectSelectorRequirement) Matches(subject AuthorizationSubject) bool {
	if r.hasMisplacedWildcard() {
		return false
	}
	// CRD validation requires Exists and DoesNotExist to have no values.
	if (r.Operator == SubjectSelectorOpExists || r.Operator == SubjectSelectorOpDoesNotExist) && len(r.Values) > 0 {
		return false
	}
	switch r.Key {
	case SubjectSelectorKeyUser:
		switch r.Operator {
		case SubjectSelectorOpIn:
			return r.isWildcard() || slices.Contains(r.Values, subject.User)
		case SubjectSelectorOpNotIn:
			return len(r.Values) > 0 && !slices.Contains(r.Values, subject.User)
		}
	case SubjectSelectorKeyGroups:
		switch r.Operator {
		case SubjectSelectorOpIn:
			if r.isWildcard() {
				return len(subject.Groups) > 0
			}
			return slices.ContainsFunc(subject.Groups, func(g string) bool { return slices.Contains(r.Values, g) })
		case SubjectSelectorOpNotIn:
			return len(r.Values) > 0 && !slices.ContainsFunc(subject.Groups, func(g string) bool { return slices.Contains(r.Values, g) })
		case SubjectSelectorOpExists:
			return len(subject.Groups) > 0
		case SubjectSelectorOpDoesNotExist:
			return len(subject.Groups) == 0
		}
	case SubjectSelectorKeyServiceAccount:
		sa, isSA := subject.serviceAccount()
		switch r.Operator {
		case SubjectSelectorOpIn:
			return isSA && (r.isWildcard() || slices.Contains(r.Values, sa))
		case SubjectSelectorOpNotIn:
			return len(r.Values) > 0 && (!isSA || !slices.Contains(r.Values, sa))
		case SubjectSelectorOpExists:
			return isSA
		case SubjectSelectorOpDoesNotExist:
			return !isSA
		}
	}
	return false
}

func matchesValue(values []string, value string) bool {
	return slices.Contains(values, "*") || slices.Contains(values, value)
}

// MatchesResource reports whether a resource request is selected by ANY resource rule.
func (m *AuthorizingMatchResources) MatchesResource(attrs AuthorizationResourceAttributes) bool {
	for i := range m.ResourceRules {
		if m.ResourceRules[i].Matches(attrs) {
			return true
		}
	}
	return false
}

// MatchesNonResource reports whether a non-resource request is selected by ANY non-resource rule.
func (m *AuthorizingMatchResources) MatchesNonResource(attrs AuthorizationNonResourceAttributes) bool {
	for i := range m.NonResourceRules {
		if m.NonResourceRules[i].Matches(attrs) {
			return true
		}
	}
	return false
}

// Matches reports whether the resource request matches the rule.
func (r *AuthorizingResourceRule) Matches(attrs AuthorizationResourceAttributes) bool {
	if !matchesValue(r.APIGroups, attrs.APIGroup) || !matchesValue(r.APIVersions, attrs.APIVersion) || !matchesValue(r.Verbs, attrs.Verb) {
		return false
	}
	if !slices.ContainsFunc(r.Resources, func(entry string) bool {
		return matchesResourceEntry(entry, attrs.Resource, attrs.Subresource)
	}) {
		return false
	}
	if len(r.Namespaces) > 0 {
		if attrs.Namespace == "" || !matchesValue(r.Namespaces, attrs.Namespace) {
			return false
		}
	}
	if len(r.ResourceNames) > 0 {
		if attrs.Name == "" || !slices.Contains(r.ResourceNames, attrs.Name) {
			return false
		}
	}
	return true
}

// matchesResourceEntry matches one resources entry: `resource` selects the parent only,
// `resource/sub` selects one subresource, and `resource/*` selects the parent and every subresource.
// Malformed entries, such as `pods/exec/x`, `pods/`, or `/exec`, never match.
func matchesResourceEntry(entry, resource, subresource string) bool {
	entryResource, entrySub, hasSub := strings.Cut(entry, "/")
	if entryResource == "" || (hasSub && (entrySub == "" || strings.Contains(entrySub, "/"))) {
		return false
	}
	if entryResource != "*" && entryResource != resource {
		return false
	}
	if !hasSub {
		return subresource == ""
	}
	return entrySub == "*" || entrySub == subresource
}

// Matches reports whether the non-resource request matches the rule.
func (r *AuthorizingNonResourceRule) Matches(attrs AuthorizationNonResourceAttributes) bool {
	if !matchesValue(r.Verbs, attrs.Verb) {
		return false
	}
	return slices.ContainsFunc(r.Paths, func(path string) bool {
		if prefix, ok := strings.CutSuffix(path, "*"); ok {
			return strings.HasPrefix(attrs.Path, prefix)
		}
		return path == attrs.Path
	})
}

// BroadSelectorWarnings returns human-readable warnings for selectors that match (almost) every
// subject or request. Kyverno returns them as admission warnings; they are not validation errors.
func (s *AuthorizingPolicySpec) BroadSelectorWarnings() []string {
	var warnings []string
	// Requirements are ANDed, so `user In ["*"]` narrows nothing: the selector is broad when the
	// remaining requirements are absent (every subject) or all negative (almost every subject).
	var narrowing []SubjectSelectorRequirement
	for _, req := range s.MatchSubjects {
		if req.Key != SubjectSelectorKeyUser || req.Operator != SubjectSelectorOpIn || !req.isWildcard() {
			narrowing = append(narrowing, req)
		}
	}
	switch {
	case len(s.MatchSubjects) == 0:
	case len(narrowing) == 0:
		warnings = append(warnings, "spec.matchSubjects: matches every subject (user In [\"*\"])")
	case !slices.ContainsFunc(narrowing, func(req SubjectSelectorRequirement) bool {
		return req.Operator != SubjectSelectorOpNotIn && req.Operator != SubjectSelectorOpDoesNotExist
	}):
		warnings = append(warnings, "spec.matchSubjects: uses only NotIn/DoesNotExist requirements and matches almost every subject")
	}
	for i, rule := range s.MatchResources.ResourceRules {
		allResources := slices.Contains(rule.Resources, "*") || slices.Contains(rule.Resources, "*/*")
		if allResources && slices.Contains(rule.APIGroups, "*") && slices.Contains(rule.Verbs, "*") {
			warnings = append(warnings, fmt.Sprintf("spec.matchResources.resourceRules[%d]: rule matches every verb on every resource", i))
		}
	}
	for i, rule := range s.MatchResources.NonResourceRules {
		if slices.Contains(rule.Paths, "*") || slices.Contains(rule.Paths, "/*") {
			warnings = append(warnings, fmt.Sprintf("spec.matchResources.nonResourceRules[%d]: rule matches every non-resource path", i))
		}
	}
	return warnings
}
