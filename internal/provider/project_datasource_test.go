package provider

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"google.golang.org/protobuf/types/known/timestamppb"

	projectv1 "go.temporal.io/cloud-sdk/api/project/v1"
	resourcev1 "go.temporal.io/cloud-sdk/api/resource/v1"
)

func TestProjectDataSourceSchema(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaResponse := &datasource.SchemaResponse{}
	NewProjectDataSource().Schema(ctx, datasource.SchemaRequest{}, schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatalf("Schema method diagnostics: %+v", schemaResponse.Diagnostics)
	}

	if diags := schemaResponse.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("Schema validation diagnostics: %+v", diags)
	}
}

func TestProjectToProjectDataModel(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	modified := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name                 string
		project              *projectv1.Project
		wantDeleteProtection bool
		wantUpdatedAt        types.String
	}{
		{
			name: "no lifecycle and never modified",
			project: &projectv1.Project{
				Id:          "proj-1",
				State:       resourcev1.ResourceState_RESOURCE_STATE_ACTIVE,
				Spec:        &projectv1.ProjectSpec{DisplayName: "payments"},
				CreatedTime: timestamppb.New(created),
			},
			wantDeleteProtection: false,
			wantUpdatedAt:        types.StringNull(),
		},
		{
			name: "delete protection enabled",
			project: &projectv1.Project{
				Id:    "proj-2",
				State: resourcev1.ResourceState_RESOURCE_STATE_ACTIVE,
				Spec: &projectv1.ProjectSpec{
					DisplayName: "payments",
					Description: "owned by payments",
					Lifecycle:   &projectv1.LifecycleSpec{EnableDeleteProtection: true},
				},
				CreatedTime:      timestamppb.New(created),
				LastModifiedTime: timestamppb.New(modified),
			},
			wantDeleteProtection: true,
			wantUpdatedAt:        types.StringValue("2026-11-02T12:00:00Z"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			model, diags := projectToProjectDataModel(tc.project)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}

			if got := model.ID.ValueString(); got != tc.project.GetId() {
				t.Errorf("id = %q, want %q", got, tc.project.GetId())
			}
			if got := model.DisplayName.ValueString(); got != tc.project.GetSpec().GetDisplayName() {
				t.Errorf("display_name = %q, want %q", got, tc.project.GetSpec().GetDisplayName())
			}
			if got := model.Description.ValueString(); got != tc.project.GetSpec().GetDescription() {
				t.Errorf("description = %q, want %q", got, tc.project.GetSpec().GetDescription())
			}
			if model.State.ValueString() == "" {
				t.Error("state is empty")
			}
			if got := model.CreatedAt.ValueString(); got != "2026-11-01T12:00:00Z" {
				t.Errorf("created_at = %q", got)
			}
			if !model.UpdatedAt.Equal(tc.wantUpdatedAt) {
				t.Errorf("updated_at = %s, want %s", model.UpdatedAt, tc.wantUpdatedAt)
			}

			protection, ok := model.Lifecycle.Attributes()["enable_delete_protection"].(types.Bool)
			if !ok || protection.IsNull() {
				t.Fatalf("enable_delete_protection missing: %s", model.Lifecycle)
			}
			if protection.ValueBool() != tc.wantDeleteProtection {
				t.Errorf("enable_delete_protection = %t, want %t", protection.ValueBool(), tc.wantDeleteProtection)
			}
		})
	}
}

func TestAccDataSource_Project(t *testing.T) {
	name := createRandomName()
	config := fmt.Sprintf(`
provider "temporalcloud" {

}

resource "temporalcloud_project" "terraform" {
  display_name = %[1]q
  description  = "data source test"
}

data "temporalcloud_project" "terraform" {
  id = temporalcloud_project.terraform.id
}
`, name)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
		},
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.temporalcloud_project.terraform", "id", "temporalcloud_project.terraform", "id"),
					resource.TestCheckResourceAttr("data.temporalcloud_project.terraform", "display_name", name),
					resource.TestCheckResourceAttr("data.temporalcloud_project.terraform", "description", "data source test"),
					resource.TestCheckResourceAttr("data.temporalcloud_project.terraform", "project_lifecycle.enable_delete_protection", "false"),
					resource.TestCheckResourceAttrSet("data.temporalcloud_project.terraform", "state"),
					resource.TestCheckResourceAttrSet("data.temporalcloud_project.terraform", "created_at"),
				),
			},
		},
	})
}
