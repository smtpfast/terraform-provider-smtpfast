package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccDomainResource(t *testing.T) {
	domain := fmt.Sprintf("tf-acc-%s.example.com", acctest.RandString(10))

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`resource "smtpfast_domain" "test" {
  domain = %q
}`, domain),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("smtpfast_domain.test", "domain", domain),
					resource.TestCheckResourceAttrSet("smtpfast_domain.test", "id"),
					resource.TestCheckResourceAttrSet("smtpfast_domain.test", "status"),
					resource.TestCheckResourceAttrSet("smtpfast_domain.test", "dns_records.#"),
				),
			},
			{
				ResourceName:      "smtpfast_domain.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestPlanApplyDomainRegion(t *testing.T) {
	skipWithoutTerraform(t)
	api, url := newFakeAPI(t)
	const name = "smtpfast_domain.test"
	config := func(region string) string {
		return fakeProviderConfig(url) + `resource "smtpfast_domain" "test" {
  domain = "mail.example.com"
` + region + `
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "region", "eu-west-2"),
					func(*terraform.State) error {
						if got := api.domains["dom_1"].RequestedRegion; got != "" {
							return fmt.Errorf("create sent region %q, want it omitted", got)
						}
						return nil
					},
				),
			},
			{
				Config: config(`  region = "eu-west-2"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config(`  region = "eu-central-1"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "region", "eu-central-1"),
					resource.TestCheckResourceAttr(name, "records.mail_from_mx.value", "feedback-smtp.eu-central-1.amazonses.com"),
				),
			},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(name, "region", "eu-central-1"),
			},
		},
	})
}

func TestPlanApplyDomainRegionErrors(t *testing.T) {
	skipWithoutTerraform(t)
	api, url := newFakeAPI(t)
	api.allowedRegions = []string{"eu-west-2"}
	config := fakeProviderConfig(url) + `resource "smtpfast_domain" "test" {
  domain = "mail.example.com"
  region = %q
}`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf(config, "us-east-1"),
				ExpectError: regexp.MustCompile("Domain region unavailable"),
			},
			{
				Config:      fmt.Sprintf(config, "eu-central-1"),
				ExpectError: regexp.MustCompile(`allowed_regions:\s+eu-west-2`),
			},
		},
	})
}
