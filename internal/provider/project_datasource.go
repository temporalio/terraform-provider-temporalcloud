package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/protobuf/types/known/timestamppb"

	cloudservicev1 "go.temporal.io/cloud-sdk/api/cloudservice/v1"
	projectv1 "go.temporal.io/cloud-sdk/api/project/v1"

	"github.com/temporalio/terraform-provider-temporalcloud/internal/client"
	"github.com/temporalio/terraform-provider-temporalcloud/internal/provider/enums"
)

type (
	projectDataSource struct {
		client *client.Client
	}

	projectDataModel struct {
		ID          types.String `tfsdk:"id"`
		State       types.String `tfsdk:"state"`
		DisplayName types.String `tfsdk:"display_name"`
		Description types.String `tfsdk:"description"`
		Lifecycle   types.Object `tfsdk:"project_lifecycle"`
		CreatedAt   types.String `tfsdk:"created_at"`
		UpdatedAt   types.String `tfsdk:"updated_at"`
	}
)

var (
	_ datasource.DataSource              = (*projectDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*projectDataSource)(nil)
)

func NewProjectDataSource() datasource.DataSource {
	return &projectDataSource{}
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	cloudClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	d.client = cloudClient
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Fetches details about an existing Temporal Cloud Project. Projects are an upcoming feature and may not be enabled for your account; contact Temporal support to request access.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The unique identifier of the Project.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"state": schema.StringAttribute{
				Description: "The current state of the Project.",
				Computed:    true,
			},
			"display_name": schema.StringAttribute{
				Description: "The display name of the Project.",
				Computed:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the Project.",
				Computed:    true,
			},
			"project_lifecycle": schema.SingleNestedAttribute{
				Description: "The lifecycle configuration of the Project.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"enable_delete_protection": schema.BoolAttribute{
						Description: "If true, the Project cannot be deleted.",
						Computed:    true,
					},
				},
			},
			"created_at": schema.StringAttribute{
				Description: "The time the Project was created, in RFC 3339 format.",
				Computed:    true,
			},
			"updated_at": schema.StringAttribute{
				Description: "The time the Project was last modified, in RFC 3339 format. Null if the Project has never been modified.",
				Computed:    true,
			},
		},
	}
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var input projectDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &input)...)
	if resp.Diagnostics.HasError() {
		return
	}

	getResp, err := d.client.CloudService().GetProject(ctx, &cloudservicev1.GetProjectRequest{
		ProjectId: input.ID.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to get Project", err.Error())
		return
	}

	model, diags := projectToProjectDataModel(getResp.GetProject())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

func projectToProjectDataModel(project *projectv1.Project) (*projectDataModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	stateStr, err := enums.FromResourceState(project.GetState())
	if err != nil {
		diags.AddError("Failed to convert resource state", err.Error())
		return nil, diags
	}

	// Unlike the resource, which must preserve whether the user wrote the block, a data source
	// always reports the effective setting: an unset lifecycle means protection is off.
	lifecycle, d := types.ObjectValue(projectLifecycleAttrs, map[string]attr.Value{
		"enable_delete_protection": types.BoolValue(project.GetSpec().GetLifecycle().GetEnableDeleteProtection()),
	})
	diags.Append(d...)
	if diags.HasError() {
		return nil, diags
	}

	return &projectDataModel{
		ID:          types.StringValue(project.GetId()),
		State:       types.StringValue(stateStr),
		DisplayName: types.StringValue(project.GetSpec().GetDisplayName()),
		Description: types.StringValue(project.GetSpec().GetDescription()),
		Lifecycle:   lifecycle,
		CreatedAt:   timestampToRFC3339(project.GetCreatedTime()),
		UpdatedAt:   timestampToRFC3339(project.GetLastModifiedTime()),
	}, diags
}

func timestampToRFC3339(ts *timestamppb.Timestamp) types.String {
	if ts == nil {
		return types.StringNull()
	}
	return types.StringValue(ts.AsTime().Format(time.RFC3339))
}
