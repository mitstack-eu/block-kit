package main

import (
	"fmt"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/verify/internal/kitbinding"
)

const secretLeakNeedle = "func TestNoSecretLeak"
const secretLeakLogsNeedle = "func TestNoSecretLeak_LogsEndpoint"
const secretLeakVerifyNeedle = "func TestNoSecretLeak_VerifyConnection"

// A block that imports operatorMainImport is taken to start through operator.Main, which serves /logs.
const operatorMainImport = kitModulePath + "/helpers/operator"

// secretSafetySuite runs the leak tests as well as checking they exist, which the shell script does not.
func secretSafetySuite(target string) SuiteResult {
	const name = "secret-safety"

	content := concatGoTestFiles(target)
	if !strings.Contains(content, secretLeakNeedle) {
		return SuiteResult{name, "fail", fmt.Sprintf("%s is missing a %s... test", target, secretLeakNeedle)}
	}

	servedBy, err := logsServedBy(target)
	if err != nil {
		return SuiteResult{name, "fail", fmt.Sprintf("could not scan %s for the %s import: %v", target, operatorMainImport, err)}
	}
	if servedBy != "" && !strings.Contains(content, secretLeakLogsNeedle) {
		return SuiteResult{name, "fail", fmt.Sprintf("%s serves /logs through %s but is missing a %s... test", target, servedBy, secretLeakLogsNeedle)}
	}

	if declaresVerifyConnection(target) {
		if !strings.Contains(content, secretLeakVerifyNeedle) {
			return SuiteResult{name, "fail", fmt.Sprintf("%s lists verify-connection but is missing a %s... test", target, secretLeakVerifyNeedle)}
		}
		if !strings.Contains(content, contract.OperationVerifyConnection) && !strings.Contains(content, "OperationVerifyConnection") {
			return SuiteResult{name, "fail", fmt.Sprintf("%s has a %s... test that never sends a %s request", target, secretLeakVerifyNeedle, contract.OperationVerifyConnection)}
		}
	}

	if detail, ok := refuseKitFake(target, "TestNoSecretLeak"); !ok {
		return SuiteResult{name, "fail", detail}
	}

	ok, output := runGoTest(target, "TestNoSecretLeak")
	if !ok {
		return SuiteResult{name, "fail", detailFromGoTestOutput(output)}
	}
	if declaresVerifyConnection(target) {
		return SuiteResult{name, "pass", "TestNoSecretLeak and TestNoSecretLeak_VerifyConnection pass, the latter sending a verify-connection request"}
	}
	return SuiteResult{name, "pass", "TestNoSecretLeak (+ the /logs variant where /logs is served) passes"}
}

// logsServedBy names the "/logs" route or the operator.Main start found in target's non-test code, and is empty when it finds neither.
func logsServedBy(target string) (string, error) {
	if anyGoFileContains(target, `"/logs"`) {
		return "a route of its own", nil
	}
	starting, err := kitbinding.ImportFiles(target, operatorMainImport)
	if err != nil || len(starting) == 0 {
		return "", err
	}
	return "operator.Main", nil
}
