package gcp_sdk_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/iam/v1"
)

// Through the - wildcard, an account whose name gives IAM no project answers
// 403 rather than 404, as the reference warns of
// projects/-/serviceAccounts/fake@example.com; an email in a service-account
// domain names its project and answers 404.
func TestIAM_WildcardOnAMissingServiceAccount(t *testing.T) {
	t.Parallel()
	svc := iamService(t)
	const fake = "projects/-/serviceAccounts/fake@example.com"
	_, err := svc.Projects.ServiceAccounts.Get(fake).Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/100000000000000000002").Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Delete(fake).Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Disable(fake, &iam.DisableServiceAccountRequest{}).Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.GetIamPolicy(fake).Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Keys.Create(fake, &iam.CreateServiceAccountKeyRequest{}).Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Keys.Get(fake + "/keys/fake-key").Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")
	_, err = svc.Projects.ServiceAccounts.Keys.Delete(fake + "/keys/fake-key").Do()
	requireGoogleErr(t, err, 403, "PERMISSION_DENIED")

	_, err = svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/missing-sa@" + harnessProject + ".iam.gserviceaccount.com").Do()
	requireGoogleErr(t, err, 404, "NOT_FOUND")
	_, err = svc.Projects.ServiceAccounts.Get("projects/" + harnessProject + "/serviceAccounts/100000000000000000002").Do()
	requireGoogleErr(t, err, 404, "NOT_FOUND")

	sa, err := svc.Projects.ServiceAccounts.Create("projects/"+harnessProject,
		&iam.CreateServiceAccountRequest{AccountId: "wildcard-keys-sa"}).Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.ServiceAccounts.Delete(sa.Name).Do() })
	_, err = svc.Projects.ServiceAccounts.Keys.Get("projects/-/serviceAccounts/" + sa.Email + "/keys/fake-key").Do()
	requireGoogleErr(t, err, 404, "NOT_FOUND")
}
