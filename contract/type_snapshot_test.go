package contract_test

// contract.ParseTypeSnapshot reads the snapshot the platform serves at GET /v1/resource-types/snapshots/{version}, as the 56-type fixture under testdata holds it.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

func TestParseTypeSnapshot_ReadsThePlatformsSnapshot(t *testing.T) {
	cases := []struct {
		label string
		check func(t *testing.T, snap contract.TypeSnapshot)
	}{
		{"its version and its 56 types", func(t *testing.T, snap contract.TypeSnapshot) {
			if snap.Version != 1 || len(snap.Types) != 56 {
				t.Errorf("Version, types = %d, %d; want 1 and the platform's 56", snap.Version, len(snap.Types))
			}
		}},
		{"aws.ec2-instance's fields", func(t *testing.T, snap contract.TypeSnapshot) {
			instance := lookup(t, snap, "aws.ec2-instance")
			if instance.ID != "aws.ec2-instance" || instance.Capability != "aws" || instance.Kind != "host" ||
				instance.Scope != "per-app" || instance.Stateful || instance.Version != 1 {
				t.Errorf("aws.ec2-instance = %+v, want id aws.ec2-instance, capability aws, kind host, scope per-app, not stateful, version 1", instance)
			}
		}},
		{"aws.ec2-instance's outputs, required, optional and undeclared", func(t *testing.T, snap contract.TypeSnapshot) {
			instance := lookup(t, snap, "aws.ec2-instance")
			if hostID, ok := instance.Output("hostId"); !ok || hostID != (contract.SnapshotOutput{Name: "hostId", Required: true}) {
				t.Errorf(`aws.ec2-instance Output("hostId") = %+v, %v; want a required plain output`, hostID, ok)
			}
			if region, ok := instance.Output("cloud.region"); !ok || region.Required || region.Secret {
				t.Errorf(`aws.ec2-instance Output("cloud.region") = %+v, %v; want an optional plain output`, region, ok)
			}
			if _, ok := instance.Output("dbName"); ok {
				t.Error(`aws.ec2-instance Output("dbName") found an output the type does not declare`)
			}
		}},
		{"aws.iam-role's secret output", func(t *testing.T, snap contract.TypeSnapshot) {
			if arn, ok := lookup(t, snap, "aws.iam-role").Output("roleArn"); !ok || !arn.Secret {
				t.Errorf(`aws.iam-role Output("roleArn") = %+v, %v; want a secret output`, arn, ok)
			}
		}},
		{"aws.ebs-volume's state, budgets, failures and prose", func(t *testing.T, snap contract.TypeSnapshot) {
			volume := lookup(t, snap, "aws.ebs-volume")
			if !volume.Stateful || volume.Category != "storage" || volume.Pricing.Priced {
				t.Errorf("aws.ebs-volume = %+v, want stateful, category storage, not priced", volume)
			}
			if volume.TimeBudgets["observe"] != "30s" || len(volume.Failures) == 0 || volume.Failures[0].Class != "transient" {
				t.Errorf("aws.ebs-volume time budgets %v, failures %+v; want observe 30s and its failure list", volume.TimeBudgets, volume.Failures)
			}
			if !strings.Contains(volume.Observe, "DescribeVolumes") || !strings.Contains(volume.Absence, "NotFound") {
				t.Errorf("aws.ebs-volume observe %q, absence %q; want the type's prose", volume.Observe, volume.Absence)
			}
		}},
		{"hetzner.k3s-cluster hosts kubernetes", func(t *testing.T, snap contract.TypeSnapshot) {
			wantField(t, "hetzner.k3s-cluster hosts", lookup(t, snap, "hetzner.k3s-cluster").Hosts, "kubernetes")
		}},
		{"ubicloud.runner relies on github", func(t *testing.T, snap contract.TypeSnapshot) {
			wantField(t, "ubicloud.runner reliesOn", lookup(t, snap, "ubicloud.runner").ReliesOn, []string{"github"})
		}},
		{"the retired host.container is not a type", func(t *testing.T, snap contract.TypeSnapshot) {
			if _, ok := snap.Lookup("host.container"); ok {
				t.Error(`Lookup("host.container") found a retired type`)
			}
		}},
		{"no type is marked endsWithSubscription, since the fixture carries no such field", func(t *testing.T, snap contract.TypeSnapshot) {
			for _, typ := range snap.Types {
				if typ.EndsWithSubscription {
					t.Errorf("type %s is marked endsWithSubscription; want none", typ.ID)
				}
			}
		}},
		{"aws.ec2-instance lists its parts", func(t *testing.T, snap contract.TypeSnapshot) {
			wantField(t, "aws.ec2-instance Parts", lookup(t, snap, "aws.ec2-instance").Parts, []contract.SnapshotPart{
				{Type: "aws.iam-role", Count: 2}, {Type: "aws.iam-instance-profile", Count: 1}, {Type: "aws.elastic-ip", Count: 1}})
		}},
		{"each part names a type the snapshot holds", func(t *testing.T, snap contract.TypeSnapshot) {
			for _, typ := range snap.Types {
				for _, part := range typ.Parts {
					if _, ok := snap.Lookup(part.Type); !ok {
						t.Errorf("type %s lists part %q, which the snapshot does not hold", typ.ID, part.Type)
					}
				}
			}
		}},
		{"aws.s3-bucket's observe spec, which makes it kit-observed", func(t *testing.T, snap contract.TypeSnapshot) {
			bucket := lookup(t, snap, "aws.s3-bucket")
			want := `{"find":{"tag":"mitstack:subscription","identity":"bucket"},"probe":{"reads":["tags","existence"],"maxReads":4},"usable":["existence"],"fullRead":{"cloudControl":"AWS::S3::Bucket"}}`
			if raw, err := json.Marshal(bucket.ObserveSpec); err != nil || string(raw) != want {
				t.Errorf("aws.s3-bucket ObserveSpec = %s, %v; want %s", raw, err, want)
			}
			if !bucket.KitObserved() || lookup(t, snap, "aws.vpc").KitObserved() {
				t.Error("KitObserved: want aws.s3-bucket, which carries a spec, and not aws.vpc, which carries none")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			snap := platformSnapshot(t)

			tc.check(t, snap)
		})
	}
}

const iamRoleType = `{"id": "aws.iam-role", "capability": "aws", "kind": "iam-role", "scope": "per-app", "version": 1}`

const instanceHead = `{"id": "aws.ec2-instance", "capability": "aws", "kind": "host", "scope": "per-app", "version": 1,`

func bucketType(fields string) string {
	return `{"version": 1, "types": [{"id": "aws.s3-bucket", "capability": "aws", "kind": "object-storage", "scope": "per-app", "version": 1, ` + fields + `}]}`
}

func lookup(t *testing.T, snap contract.TypeSnapshot, id string) contract.SnapshotType {
	t.Helper()
	typ, ok := snap.Lookup(id)
	if !ok {
		t.Fatalf("Lookup(%q) found nothing", id)
	}
	return typ
}

func bucketOutput(t *testing.T, raw, name string) contract.SnapshotOutput {
	t.Helper()
	snap, err := contract.ParseTypeSnapshot([]byte(raw))
	if err != nil {
		t.Fatalf("ParseTypeSnapshot(%s): %v", raw, err)
	}
	out, ok := lookup(t, snap, "aws.s3-bucket").Output(name)
	if !ok {
		t.Fatalf("ParseTypeSnapshot(%s): aws.s3-bucket declares no output %q", raw, name)
	}
	return out
}

func bucketSpec(spec string) string {
	return bucketType(`"observeSpec": {` + spec + `}`)
}

func repositoryReading(output string) string {
	return `{"version": 1, "types": [{"id": "aws.ecr-repository", "capability": "aws", "kind": "container-repository", "scope": "per-app", "version": 1,` +
		` "outputs": [{"name": "registryHost", "required": true}, {"name": "pushRoleArn", "secret": true}], "observeSpec": {"find": {"tag": "t", "identity": "repositoryName"},` +
		` "probe": {"reads": ["existence", "tags"], "maxReads": 2}, "fullRead": {"cloudControl": "AWS::ECR::Repository"}, "outputs": [` + output + `]}}]}`
}

func TestParseTypeSnapshot_RefusesASnapshotItCannotUse(t *testing.T) {
	cases := []struct {
		label, raw string
		wants      []string
	}{
		{"not JSON", `{"version": 1, "types": [`, nil},
		{"no types", `{"version": 1, "types": []}`, []string{"type"}},
		{"no types key", `{"version": 1}`, []string{"type"}},
		{"one type id twice", `{"version": 1, "types": [{"id": "aws.vpc", "capability": "aws", "kind": "network", "scope": "per-app", "version": 1},` +
			` {"id": "aws.vpc", "capability": "aws", "kind": "network", "scope": "per-app", "version": 2}]}`, []string{"aws.vpc"}},
		{"a part whose count is below one", `{"version": 1, "types": [` + instanceHead + ` "parts": [{"type": "aws.iam-role", "count": 0}]}, ` +
			iamRoleType + `]}`, []string{"aws.ec2-instance", "aws.iam-role", "count"}},
		{"a part with no type", `{"version": 1, "types": [` + instanceHead + ` "parts": [{"count": 1}]}]}`, []string{"aws.ec2-instance", "type"}},
		{"a part keyed kind alone", `{"version": 1, "types": [` + instanceHead + ` "parts": [{"kind": "aws.iam-role", "count": 1}]}, ` +
			iamRoleType + `]}`, []string{"aws.ec2-instance", "type"}},
		{"a part whose type the snapshot does not hold", `{"version": 1, "types": [` + instanceHead +
			` "parts": [{"type": "aws.iam-instance-profile", "count": 1}]}, ` + iamRoleType + `]}`, []string{"aws.ec2-instance", "aws.iam-instance-profile"}},
		{"an observe spec with find but no probe", bucketSpec(`"find": {"tag": "t", "identity": "bucket"}, "fullRead": {"cloudControl": "AWS::S3::Bucket"}`),
			[]string{"aws.s3-bucket", "probe"}},
		{"an observe spec naming a check beside find", bucketSpec(`"named": "NodeReported", "find": {"tag": "t", "identity": "bucket"}`),
			[]string{"aws.s3-bucket", "NodeReported"}},
		{"an observe spec whose fullRead names both", bucketSpec(`"find": {"tag": "t", "identity": "bucket"}, "probe": {"reads": ["tags"], "maxReads": 1},` +
			` "fullRead": {"cloudControl": "AWS::S3::Bucket", "collection": "/buckets/{id}"}`), []string{"aws.s3-bucket", "exactly one"}},
		{"an observe spec whose maxReads is below one", bucketSpec(`"find": {"tag": "t", "identity": "bucket"}, "probe": {"reads": ["tags"], "maxReads": 0},` +
			` "fullRead": {"cloudControl": "AWS::S3::Bucket"}`), []string{"aws.s3-bucket", "maxReads"}},
		{"an observe spec reading a secret output", repositoryReading(`{"name": "pushRoleArn", "property": "RoleArn"}`), []string{"aws.ecr-repository", "pushRoleArn", "plain"}},
		{"an observe spec reading an output the type does not declare", repositoryReading(`{"name": "registryUrl", "property": "RepositoryUri"}`), []string{"registryUrl", "plain"}},
		{"an observe spec reading an output from no property", repositoryReading(`{"name": "registryHost"}`), []string{"registryHost", "property"}},
		{"a health freshness that is no duration", bucketType(`"health": {"freshness": "hourly"}`), []string{"aws.s3-bucket", "freshness", "hourly"}},
		{"an observe spec reading a part the kit does not know", repositoryReading(`{"name": "registryHost", "property": "RepositoryUri", "part": "path"}`), []string{"registryHost", `"path"`}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			_, err := contract.ParseTypeSnapshot([]byte(tc.raw))

			requireErrorNaming(t, "ParseTypeSnapshot("+tc.raw+")", err, tc.wants...)
		})
	}
}

func TestParseTypeSnapshot_ReadsEachTypesMarkAndParts(t *testing.T) {
	contribution := func(field string) string {
		return `{"version": 2, "types": [{"id": "github.scaffold-contribution", "capability": "github",` +
			` "kind": "scaffold-contribution", "scope": "per-app", "version": 1` + field + `}]}`
	}
	ends := func(snap contract.TypeSnapshot) any {
		typ, _ := snap.Lookup("github.scaffold-contribution")
		return typ.EndsWithSubscription
	}
	freshness := func(snap contract.TypeSnapshot) any {
		typ, _ := snap.Lookup("github.scaffold-contribution")
		limit, ok := typ.FreshnessLimit()
		return fmt.Sprint(limit, ok)
	}
	cases := []struct {
		label, raw string
		got        func(snap contract.TypeSnapshot) any
		want       any
	}{
		{"a type without endsWithSubscription reads as unmarked", contribution(``), ends, false},
		{"a type marked endsWithSubscription false reads as unmarked", contribution(`, "endsWithSubscription": false`), ends, false},
		{"a type marked endsWithSubscription true reads as marked", contribution(`, "endsWithSubscription": true`), ends, true},
		{"a type's health freshness reads as its freshness limit", contribution(`, "health": {"signals": ["x"], "freshness": "6h"}`), freshness, "6h0m0s true"},
		{"a type declaring no health has no freshness limit of its own", contribution(``), freshness, "0s false"},
		{"each part's type and count", `{"version": 3, "types": [{"id": "aws.ec2-instance", "capability": "aws", "kind": "host", "scope": "per-app", "version": 2,` +
			` "parts": [{"type": "aws.iam-role", "count": 2}, {"type": "aws.iam-instance-profile", "count": 1}, {"type": "aws.elastic-ip", "count": 1}]}, ` +
			iamRoleType + `, {"id": "aws.iam-instance-profile", "capability": "aws", "kind": "instance-profile", "scope": "per-app", "version": 1},` +
			` {"id": "aws.elastic-ip", "capability": "aws", "kind": "ip-address", "scope": "per-app", "version": 1}]}`,
			func(snap contract.TypeSnapshot) any {
				instance, _ := snap.Lookup("aws.ec2-instance")
				return instance.Parts
			}, []contract.SnapshotPart{{Type: "aws.iam-role", Count: 2}, {Type: "aws.iam-instance-profile", Count: 1}, {Type: "aws.elastic-ip", Count: 1}}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			snap, err := contract.ParseTypeSnapshot([]byte(tc.raw))

			if err != nil {
				t.Fatalf("ParseTypeSnapshot(%s): %v", tc.raw, err)
			}
			wantField(t, "ParseTypeSnapshot("+tc.raw+")", tc.got(snap), tc.want)
		})
	}
}

func TestParseTypeSnapshot_ReadsEachOutputsSchemaAsCanonicalJSON(t *testing.T) {
	cases := []struct {
		label, output string
		want          contract.SnapshotOutput
	}{
		{"a schema reads with its keys sorted and its spacing dropped", `{"name": "bucketName", "required": true, "schema": { "type": "string", "pattern": "^[a-z0-9-]+$" }}`,
			contract.SnapshotOutput{Name: "bucketName", Required: true, Schema: `{"pattern":"^[a-z0-9-]+$","type":"string"}`}},
		{"a secret output keeps its flags beside its schema", `{"name": "secretKey", "secret": true, "schema": {"type": "string", "minLength": 40}}`,
			contract.SnapshotOutput{Name: "secretKey", Secret: true, Schema: `{"minLength":40,"type":"string"}`}},
		{"an output carrying no schema reads as having none", `{"name": "bucketName", "required": true}`, contract.SnapshotOutput{Name: "bucketName", Required: true}},
		{"an output whose schema is null reads as having none", `{"name": "bucketName", "required": true, "schema": null}`, contract.SnapshotOutput{Name: "bucketName", Required: true}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := bucketOutput(t, bucketType(`"outputs": [`+tc.output+`]`), tc.want.Name)

			wantField(t, "aws.s3-bucket "+tc.want.Name, got, tc.want)
		})
	}
}

func TestParseTypeSnapshot_RefusesAnOutputSchemaHoldingANumberPastFloat64(t *testing.T) {
	_, err := contract.ParseTypeSnapshot([]byte(bucketType(`"outputs": [{"name": "bucketName", "schema": {"type": "integer", "maximum": 1e999}}]`)))

	if err == nil || !strings.Contains(err.Error(), "an output's schema cannot be read as JSON") {
		t.Errorf("ParseTypeSnapshot of a schema holding 1e999 = %v; want a refusal naming the output's schema", err)
	}
}

func TestSnapshotOutput_WritesItsSchemaAsTheJSONObjectItRead(t *testing.T) {
	cases := []struct {
		label string
		value any
		want  string
	}{
		{"a schema writes as an object", contract.SnapshotOutput{Name: "bucketName", Required: true, Schema: `{"pattern":"^[a-z0-9-]+$","type":"string"}`},
			`{"name":"bucketName","secret":false,"required":true,"schema":{"pattern":"^[a-z0-9-]+$","type":"string"}}`},
		{"no schema writes no schema key", contract.SnapshotOutput{Name: "bucketName", Required: true},
			`{"name":"bucketName","secret":false,"required":true}`},
		{"no schema written on its own writes null", contract.OutputSchema(""), `null`},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			raw, err := json.Marshal(tc.value)

			if err != nil || string(raw) != tc.want {
				t.Errorf("json.Marshal(%+v) = %s, %v; want %s", tc.value, raw, err, tc.want)
			}
		})
	}
}
