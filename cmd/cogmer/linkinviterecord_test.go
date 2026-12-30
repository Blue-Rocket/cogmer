package main

import (
	"reflect"
	"testing"
)

// The record this machine gives a reply's page is the one the passkey signed, whatever the signing page
// showed beside it, since the page names the room only from a record whose hash the passkey approved.
// Each field is set through reflection, so that one added to the record and not kept fails here.
func TestAKeptInvitationGivesBackTheRecordThePasskeySigned(t *testing.T) {
	var rec LinkInvite
	v := reflect.ValueOf(&rec).Elem()
	for i := range v.NumField() {
		switch f := v.Field(i); f.Kind() {
		case reflect.String:
			f.SetString("value of " + v.Type().Field(i).Name)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int, reflect.Int64:
			f.SetInt(1_800_000_000)
		}
	}
	rec.Scheme = linkInviteScheme
	got := invitationOf(rec).record(rec.User)
	g := reflect.ValueOf(got)
	for i := range v.NumField() {
		name := v.Type().Field(i).Name
		if name == "Assertion" {
			continue // the link carries the passkey's answer, and the hash it approves leaves it out
		}
		if f := v.Field(i); f.IsZero() {
			t.Errorf("%s is not set by this test, which cannot say whether it is kept", name)
		} else if !reflect.DeepEqual(f.Interface(), g.Field(i).Interface()) {
			t.Errorf("%s was %v when signed, and the kept invitation gives %v", name, f.Interface(), g.Field(i).Interface())
		}
	}
}
