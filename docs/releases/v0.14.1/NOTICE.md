# contexty v0.14.1

All four modules now require Go 1.27.5 or later. Core and the PostgreSQL
and Redis adapters previously accepted Go 1.27.1. Chat already required
1.27.5. Update local and CI toolchains before upgrading.

Run `go get github.com/skosovsky/contexty@v0.14.1` and include each
adapter or chat module you use at the same version. Run `go mod tidy`
and your application tests. No API or stored data changes are required
when upgrading from v0.14.0.

To roll back, restore your previous go.mod and go.sum or pin all used
contexty modules to v0.14.0 and run `go mod tidy`.
