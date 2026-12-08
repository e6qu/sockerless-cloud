package main

import (
	"slices"
	"testing"
)

func TestAWSMergeTags(t *testing.T) {
	t.Parallel()
	tags := []EC2Tag{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}
	got := awsMergeTags(tags, []EC2Tag{{Key: "c", Value: "3"}, {Key: "a", Value: "9"}})
	want := []EC2Tag{{Key: "a", Value: "9"}, {Key: "b", Value: "2"}, {Key: "c", Value: "3"}}
	if !slices.Equal(got, want) {
		t.Fatalf("awsMergeTags = %v, want %v", got, want)
	}
	if tags[0].Value != "1" {
		t.Fatalf("awsMergeTags changed its input: %v", tags)
	}
}

func TestAWSRemoveTags(t *testing.T) {
	t.Parallel()
	tags := []KMSTag{{TagKey: "a", TagValue: "1"}, {TagKey: "b", TagValue: "2"}, {TagKey: "c", TagValue: "3"}}
	got := awsRemoveTags(tags, awsTagKeySet([]string{"b", "missing"}))
	want := []KMSTag{{TagKey: "a", TagValue: "1"}, {TagKey: "c", TagValue: "3"}}
	if !slices.Equal(got, want) {
		t.Fatalf("awsRemoveTags = %v, want %v", got, want)
	}
	if tags[1].TagKey != "b" {
		t.Fatalf("awsRemoveTags changed its input: %v", tags)
	}
	if got := awsRemoveTags(tags, awsTagKeySet([]string{"a", "b", "c"})); got == nil || len(got) != 0 {
		t.Fatalf("awsRemoveTags of every tag = %#v, want an empty set", got)
	}
}
