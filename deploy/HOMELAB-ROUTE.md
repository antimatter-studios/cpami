# The `/dashboard` route, on the homelab (not on `antimatter-vps`)

## Why here

The VPS's only job for `ai.homelab.antimatter-studios.com` is to send it to the
Pi:

```
browser → any node :443  Traefik  (TLS ends, wildcard *.homelab.antimatter-studios.com)
          └─▶ Service homelab-tunnel → s2:20080 → ssh tunnel → Pi :80 Traefik
                                                       └─▶ ai.homelab… → the gateway
```

That wildcard rule is `*.homelab…` with path `/` to `homelab-tunnel`, and it
already covers this host. **Nothing in `antimatter-vps` needs to change**: adding
a path there would only be a second place to keep in step with the Pi.

So the route belongs in `homelab-server`, where `ai.homelab…` is answered, beside
`copyparty` and `immich`.

## What exists on the Pi

- `files/k3s/traefik-config.yaml`: one Traefik (`web` on port 80), which trusts
  `10.42.0.0/16` for `X-Forwarded-For` and keeps the header that arrives.
- `go/copyparty.go`: the pattern to copy — a Namespace, a Deployment, a Service,
  and `networking.NewIngress` with `IngressClassName: traefik`, `Host`, `Path /`,
  `PathType: Prefix`.
- **The gateway's route on `ai.homelab…` is not declared in this repository.**
  `rg 'ai\.homelab'` finds nothing in `homelab-server`, so it is one of the
  hand-made Ingresses the 2026-09-30 design calls "Ingresses nobody declared".
  A new Ingress on the same host with `/dashboard` is more specific than that one's
  `/`, so the two overlap without touching it.

## The change: `go/cpami.go`

```go
package main

// cpami is the read layer beside the gateway, at /dashboard on the gateway's own
// host. It is not a new name: the wildcard from antimatter-vps already sends
// ai.homelab… here, and this route is more specific than the gateway's /, so
// only /dashboard reaches it.
type cpamiArgs struct {
	image         string
	managementKey string
	host          string // ai.homelab.antimatter-studios.com
}

func (p *program) cpami(ctx *pulumi.Context, args cpamiArgs, provider *kubernetes.Provider, priorityClassName pulumi.StringInput) {
	namespace := must(core.NewNamespace(ctx, "cpami", &core.NamespaceArgs{
		Metadata: meta.ObjectMetaArgs{Name: pulumi.StringPtr("cpami")},
	}, pulumi.Provider(provider)))
	ns := namespace.Metadata.Name().Elem()

	cfg := must(core.NewSecret(ctx, "cpami-config", &core.SecretArgs{
		Metadata: meta.ObjectMetaArgs{Name: pulumi.StringPtr("cpami-config"), Namespace: ns},
		StringData: pulumi.StringMap{
			"config.json": pulumi.String(`{"gateway-url":"https://` + args.host + `","management-key":"` + args.managementKey + `"}`),
		},
	}, pulumi.Provider(provider)))

	deployment := must(apps.NewDeployment(ctx, "cpami", &apps.DeploymentArgs{
		Metadata: meta.ObjectMetaArgs{Name: pulumi.StringPtr("cpami"), Namespace: ns},
		Spec: apps.DeploymentSpecArgs{
			Replicas: pulumi.IntPtr(1),
			Selector: &meta.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"app": pulumi.String("cpami")}},
			Template: &core.PodTemplateSpecArgs{
				Metadata: &meta.ObjectMetaArgs{Labels: pulumi.StringMap{"app": pulumi.String("cpami")}},
				Spec: &core.PodSpecArgs{
					EnableServiceLinks: pulumi.BoolPtr(false),
					PriorityClassName:  priorityClassName,
					Containers: core.ContainerArray{&core.ContainerArgs{
						Name:  pulumi.StringPtr("cpami"),
						Image: pulumi.StringPtr(args.image),
						// The gateway is HTTPS from here, so the CA is mounted; and the
						// TLS proxy in front means this pod only sees http.
						Args: pulumi.StringArray{pulumi.String("serve"), pulumi.String("--dashboard-url"), pulumi.String("http://0.0.0.0:8099"), pulumi.String("--secure-cookies")},
						Ports: core.ContainerPortArray{&core.ContainerPortArgs{Name: pulumi.StringPtr("http"), ContainerPort: pulumi.IntPtr(8099)}},
						Env: core.EnvVarArray{
							&core.EnvVarArgs{Name: pulumi.StringPtr("CPAMI_CONFIG_FILE"), Value: pulumi.StringPtr("/etc/cpami/config.json")},
							&core.EnvVarArgs{Name: pulumi.StringPtr("CPAMI_OPENSCALE_SESSION"), Value: pulumi.StringPtr("/state/openscale.json")},
						},
						VolumeMounts: core.VolumeMountArray{
							&core.VolumeMountArgs{Name: pulumi.StringPtr("config"), MountPath: pulumi.StringPtr("/etc/cpami/config.json"), SubPath: pulumi.StringPtr("config.json"), ReadOnly: pulumi.BoolPtr(true)},
							&core.VolumeMountArgs{Name: pulumi.StringPtr("ca"), MountPath: pulumi.StringPtr("/etc/ssl/certs"), ReadOnly: pulumi.BoolPtr(true)},
							&core.VolumeMountArgs{Name: pulumi.StringPtr("state"), MountPath: pulumi.StringPtr("/state")},
						},
						ReadinessProbe: &core.ProbeArgs{HttpGet: &core.HTTPGetActionArgs{Path: pulumi.StringPtr("/healthz"), Port: pulumi.StringPtr("http")}, PeriodSeconds: pulumi.IntPtr(10)},
						LivenessProbe:  &core.ProbeArgs{HttpGet: &core.HTTPGetActionArgs{Path: pulumi.StringPtr("/healthz"), Port: pulumi.StringPtr("http")}, PeriodSeconds: pulumi.IntPtr(30)},
						SecurityContext: &core.SecurityContextArgs{
							RunAsNonRoot: pulumi.BoolPtr(false),
							AllowPrivilegeEscalation: pulumi.BoolPtr(false),
							ReadOnlyRootFilesystem: pulumi.BoolPtr(true),
							Capabilities: &core.CapabilitiesArgs{Drop: pulumi.StringArray{pulumi.String("ALL")}},
						},
					}},
					Volumes: core.VolumeArray{
						&core.VolumeArgs{Name: pulumi.StringPtr("config"), Secret: &core.SecretVolumeSourceArgs{SecretName: cfg.Metadata.Name().Elem()}},
						&core.VolumeArgs{Name: pulumi.StringPtr("ca"), ConfigMap: &core.ConfigMapVolumeSourceArgs{Name: pulumi.StringPtr("ca-certificates")}},
						&core.VolumeArgs{Name: pulumi.StringPtr("state"), EmptyDir: &core.EmptyDirVolumeSourceArgs{}},
					},
				},
			},
		},
	}, pulumi.Provider(provider)))

	service := must(core.NewService(ctx, "cpami", &core.ServiceArgs{
		Metadata: meta.ObjectMetaArgs{Name: pulumi.StringPtr("cpami"), Namespace: ns},
		Spec: &core.ServiceSpecArgs{
			Ports: core.ServicePortArray{&core.ServicePortArgs{Name: pulumi.StringPtr("http"), Port: pulumi.IntPtr(80), TargetPort: pulumi.StringPtr("http")}},
			Selector: pulumi.StringMap{"app": pulumi.String("cpami")},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{deployment})))

	// The prefix is stripped, because CPAMI serves `/`, `/api/*` and `/login`.
	strip := must(apiextensions.NewCustomResource(ctx, "cpami-strip", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.StringPtr("traefik.io/v1alpha1"),
		Kind:       pulumi.StringPtr("Middleware"),
		Metadata:   meta.ObjectMetaArgs{Name: pulumi.StringPtr("cpami-strip"), Namespace: ns},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{"stripPrefix": map[string]any{"prefixes": []string{"/dashboard"}}},
		},
	}, pulumi.Provider(provider)))

	// The host stays the gateway's: this path is more specific than its `/`, so
	// /dashboard is this and everything else on ai.homelab… is the gateway.
	must(networking.NewIngress(ctx, "cpami", &networking.IngressArgs{
		Metadata: meta.ObjectMetaArgs{
			Name:      pulumi.StringPtr("cpami"),
			Namespace: ns,
			Annotations: pulumi.StringMap{
				"traefik.ingress.kubernetes.io/router.middlewares": pulumi.String("cpami-cpami-strip@" + "kubernetescrd"),
			},
		},
		Spec: networking.IngressSpecArgs{
			IngressClassName: pulumi.StringPtr("traefik"),
			Rules: networking.IngressRuleArray{&networking.IngressRuleArgs{
				Host: pulumi.StringPtr(args.host),
				Http: &networking.HTTPIngressRuleValueArgs{
					Paths: networking.HTTPIngressPathArray{&networking.HTTPIngressPathArgs{
						Path:     pulumi.StringPtr("/dashboard"),
						PathType: pulumi.StringPtr("Prefix"),
						Backend: &networking.IngressBackendArgs{Service: &networking.IngressServiceBackendArgs{
							Name: service.Metadata.Name().Elem(),
							Port: &networking.ServiceBackendPortArgs{Number: pulumi.IntPtr(80)},
						}},
					}},
				},
			}},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{service, strip})))
}
```

Then, in `go/main.go`, beside `p.copyparty(...)`:

```go
p.cpami(ctx, cpamiArgs{
	image:         settings.Get("cpamiImage"),         // ghcr.io/antimatter-studios/cpami:edge
	managementKey: settings.Get("cpamiManagementKey"), // the gateway's, from .env
	host:          "ai.homelab.antimatter-studios.com",
}, cluster, infraCritical.Metadata.Name().Elem())
```

and the two settings entries beside the existing ones.

## Find the undeclared route first

The gateway's route on that host is not in this repository, so look at it before
adding the path — one command on the Pi says which Ingress answers `ai.homelab…`
and what it points at:

```sh
sudo k3s kubectl get ingress -A -o wide | grep -E 'ai\.homelab|homelab'
sudo k3s kubectl get ingress -A -o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name}: {.spec.rules[*].host}{"\n"}{end}'
```

If that route is an Ingress for the whole host with `/`, the new one above
overlaps it and wins for `/dashboard`. If it is a `traefik.io` `IngressRoute`,
add `PathPrefix(`/dashboard`)` to that route instead, with the same `stripPrefix`
middleware, and skip the Ingress.

## Verify, in this order

```sh
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/healthz    # 200, the gateway
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/dashboard  # 401, CPAMI
curl -s https://ai.homelab.antimatter-studios.com/dashboard | grep -c 'name="key"'              # 1, the form
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke -base https://ai.homelab.antimatter-studios.com/dashboard
# 41 checks, 0 failed
```

The second and third lines are the whole point: the gateway's `/healthz` on the
same host still answers, and `/dashboard` is CPAMI.
