package authz

const ResourceSupplier = "supplier"

var (
	SupplierRead  = Permission{Resource: ResourceSupplier, Action: ActionRead}
	SupplierWrite = Permission{Resource: ResourceSupplier, Action: ActionWrite}
)

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceSupplier,
		LabelKey: "Supplier Management",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "Read supplier applications", DescriptionKey: "View supplier records and applications."},
			{Action: ActionWrite, LabelKey: "Manage suppliers", DescriptionKey: "Review applications and change supplier status or terms."},
		},
	})
}
