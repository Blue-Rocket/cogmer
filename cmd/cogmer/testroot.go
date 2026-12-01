//go:build testroot

package main

// A build with the testroot tag, which only the container tests make, also takes the test
// root's key as one of cogmer's root keys, so that a container test can certify a test domain
// (D-356, the root certifies an operator's domain, name and key for a period). A release
// never carries the tag. The key is the one testRoot in domaincert_test.go derives.
const testRootKey = "p256:Aky6sRZN49HN7S-hYKAS0gKVESPjfdqBt4GYesfr9Ary"

func init() { testRootKeys = append(testRootKeys, testRootKey) }
