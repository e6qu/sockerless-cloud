package main

// awsTag is a tag in whichever wire shape a service gives it; the tag key
// identifies it within a resource's tag set.
type awsTag interface {
	tagKey() string
}

func (t CFTag) tagKey() string  { return t.Key }
func (t EFSTag) tagKey() string { return t.Key }
func (t IAMTag) tagKey() string { return t.Key }
func (t KMSTag) tagKey() string { return t.TagKey }
func (t SFNTag) tagKey() string { return t.Key }
func (t EC2Tag) tagKey() string { return t.Key }
func (t acmTag) tagKey() string { return t.Key }
func (t ASGTag) tagKey() string { return t.Key }
func (t SMTag) tagKey() string  { return t.Key }
func (t ECSTag) tagKey() string { return t.Key }

// awsMergeTags returns tags with each incoming tag applied: a tag whose key
// the set holds replaces it in place, any other joins the end.
func awsMergeTags[T awsTag](tags, incoming []T) []T {
	out := append([]T(nil), tags...)
	at := make(map[string]int, len(out)+len(incoming))
	for i, t := range out {
		at[t.tagKey()] = i
	}
	for _, t := range incoming {
		if i, ok := at[t.tagKey()]; ok {
			out[i] = t
			continue
		}
		at[t.tagKey()] = len(out)
		out = append(out, t)
	}
	return out
}

// awsRemoveTags returns tags without those whose key remove holds.
func awsRemoveTags[T awsTag](tags []T, remove map[string]bool) []T {
	out := make([]T, 0, len(tags))
	for _, t := range tags {
		if !remove[t.tagKey()] {
			out = append(out, t)
		}
	}
	return out
}

func awsTagKeySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, k := range keys {
		set[k] = true
	}
	return set
}
