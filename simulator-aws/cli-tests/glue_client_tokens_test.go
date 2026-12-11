package aws_cli_test

import (
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGlueCLI_ClientTokenReplaysTheFirstAnswer(t *testing.T) {
	t.Parallel()
	glossaryID := strings.TrimSpace(runCLI(t, awsCLI("glue", "create-glossary",
		"--name", uniquename.New("cli-tokens"), "--query", "Id", "--output", "text")))
	require.NotEmpty(t, glossaryID)
	t.Cleanup(func() { _ = awsCLI("glue", "delete-glossary", "--identifier", glossaryID).Run() })

	token := uniquename.New("cli-term-token")
	create := func(name string) []string {
		return []string{"glue", "create-glossary-term", "--glossary-identifier", glossaryID,
			"--name", name, "--client-token", token, "--query", "Id", "--output", "text"}
	}
	first := strings.TrimSpace(runCLI(t, awsCLI(create("Gross Margin")...)))
	retry := strings.TrimSpace(runCLI(t, awsCLI(create("Gross Margin")...)))
	assert.Equal(t, first, retry, "a retry under the same client token answers the first term")

	out := runCLIExpectError(t, awsCLI(create("Net Margin")...))
	assert.Contains(t, out, "IdempotentParameterMismatchException")
}
