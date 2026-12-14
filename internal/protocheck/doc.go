// Package protocheck holds tests that check the generated bindings in
// tari_generated against the .proto sources in tari_protos and against this
// module's go.mod. It has no API: the bindings and the sources are both
// produced by scripts/update-tari-grpc.sh, and these tests fail when one of
// them was edited by hand or not regenerated.
package protocheck
