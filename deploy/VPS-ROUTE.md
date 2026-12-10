# The `/dashboard` route on `ai.homelab.antimatter-studios.com`

Read this with `deploy/PUBLIC-ROUTE.md`: that file is the proxy in general, this
one is the **specific** change for `antimatter-vps`, where the wildcard already
sends that host to the Pi.

## What the stack does today

```
browser → any node :443  Traefik  (TLS ends, wildcard *.homelab.antimatter-studios.com)
          └─▶ Service homelab-tunnel → s2:20080 → ssh tunnel → Pi :80 Traefik
                                                       └─▶ ai.homelab… → the gateway
```

`src/homelab.ts` declares one Ingress for `*.homelab.antimatter-studios.com`
(and `extraHosts`), with every path `/` to `homelab-tunnel:80`. `ai.homelab…` is
inside that wildcard, so the Pi answers it — the gateway's `/v0/*`, `/v1/*` and
`healthz` — and `/dashboard` is `404` because nothing on the Pi knows that path.

## The change, and why it is a second route, not a new host

Traefik resolves by the most specific rule first, so

```
Host(`ai.homelab.antimatter-studios.com`) && PathPrefix(`/dashboard`)
```

wins over `HostRegexp(`*.homelab.antimatter-studios.com`) && PathPrefix(`/`)`
for `/dashboard` on that host only. Everything else on the host — the gateway's
`/v0/*`, `/v1/*`, `healthz` — keeps its route through the wildcard to the Pi.
**Same subdomain, overlapping, mounted at `/dashboard`**, exactly.

CPAMI runs as a pod in this cluster, beside the gateway's route, so it is:

```ts
// src/cpami.ts — a new component, in the style of src/homelab.ts
import * as pulumi from "@pulumi/pulumi";
import * as k8s from "@pulumi/kubernetes";

export interface CpamiArgs {
    kubeconfig: pulumi.Input<string>;
    /** ghcr.io/antimatter-studios/cpami:<tag>, built by .github/workflows/image.yml */
    image: string;
    /** The gateway's management key; a Secret, never a literal in the stack. */
    managementKey: string;
    /** https://ai.homelab.antimatter-studios.com — the same host, not a new one. */
    host: string;
    domain: string;
    /** homelab-wildcard-tls: the wildcard certificate already covers this host. */
    tlsSecret: string;
}

export class Cpami extends pulumi.ComponentResource {
    constructor(name: string, args: CpamiArgs, opts?: pulumi.ComponentResourceOptions) {
        super("antimatter:infra:Cpami", name, {}, opts);
        const provider = new k8s.Provider(`${name}-k8s`, { kubeconfig: args.kubeconfig }, { parent: this });
        const o = { provider, parent: this };
        const namespace = "ai-gateway";

        const secret = new k8s.core.v1.Secret(`${name}-key`, {
            metadata: { name: "cpami-key", namespace },
            stringData: { "management-key": args.managementKey },
        }, o);

        new k8s.apps.v1.Deployment(`${name}`, {
            metadata: { name: "cpami", namespace },
            spec: {
                replicas: 1,
                selector: { matchLabels: { app: "cpami" } },
                template: {
                    metadata: { labels: { app: "cpami" } },
                    spec: {
                        enableServiceLinks: false,
                        containers: [{
                            name: "cpami",
                            image: args.image,
                            args: ["serve", "--secure-cookies", "--dashboard-url", "http://0.0.0.0:8099"],
                            ports: [{ name: "http", containerPort: 8099 }],
                            env: [
                                { name: "CPAMI_GATEWAY_URL", value: `https://${args.host}` },
                                {
                                    name: "CPAMI_MANAGEMENT_KEY",
                                    valueFrom: { secretKeyRef: { name: "cpami-key", key: "management-key" } },
                                },
                                // A TLS proxy in front means the pod only sees http.
                                { name: "CPAMI_SECURE_COOKIES", value: "1" },
                            ],
                            readinessProbe: { httpGet: { path: "/healthz", port: "http" }, periodSeconds: 10 },
                            livenessProbe: { httpGet: { path: "/healthz", port: "http" }, periodSeconds: 30 },
                            resources: { requests: { cpu: "10m", memory: "16Mi" }, limits: { memory: "64Mi" } },
                            securityContext: {
                                runAsNonRoot: false,
                                allowPrivilegeEscalation: false,
                                readOnlyRootFilesystem: true,
                                capabilities: { drop: ["ALL"] },
                            },
                        }],
                    },
                },
            },
        }, { ...o, dependsOn: [secret] });

        new k8s.core.v1.Service(`${name}`, {
            metadata: { name: "cpami", namespace },
            spec: { ports: [{ name: "http", port: 80, targetPort: "http" }], selector: { app: "cpami" } },
        }, o);

        new k8s.apiextensions.CustomResource(`${name}-route`, {
            apiVersion: "traefik.io/v1alpha1",
            kind: "IngressRoute",
            metadata: { name: "cpami", namespace },
            spec: {
                entryPoints: ["websecure"],
                routes: [{
                    // The longer, host-specific rule wins over the wildcard's `/`.
                    match: `Host(\`${args.host}\`) && PathPrefix(\`/dashboard\`)`,
                    kind: "Rule",
                    // CPAMI serves `/`, `/api/*` and `/login`; the prefix is stripped.
                    middlewares: [{ name: "cpami-strip" }],
                    services: [{ name: "cpami", port: 80 }],
                }],
                tls: { secretName: args.tlsSecret },
            },
        }, o);

        new k8s.apiextensions.CustomResource(`${name}-strip`, {
            apiVersion: "traefik.io/v1alpha1",
            kind: "Middleware",
            metadata: { name: "cpami-strip", namespace },
            spec: { stripPrefix: { prefixes: ["/dashboard"] } },
        }, o);
    }
}
```

Then in `index.ts`, beside `new Homelab(…)`:

```ts
const cpamiConfig = config.requireObject<CpamiConfig>("antimatter-vps:cpami");
...
cpamiConfig.enabled
    ? new Cpami("cpami", {
          kubeconfig: kubeconfig!,
          image: cpamiConfig.image,
          managementKey: cpamiConfig.managementKey,
          host: `ai.${homelabConfig.domain}`,
          domain: homelabConfig.domain,
          tlsSecret: "homelab-wildcard-tls",
      }, softwareOpts)
    : undefined,
```

and in `Pulumi.prod.yaml`:

```yaml
  antimatter-vps:cpami:
    enabled: true
    # .github/workflows/image.yml pushes this on a tag, and :edge on main.
    image: ghcr.io/antimatter-studios/cpami:0.1.7
    # The gateway's management key, encrypted by `pulumi config set --secret`.
    managementKey:
      secure: …
```

## Verify, in this order

```sh
# 1. the same host still answers the gateway
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/healthz        # 200
# 2. the new path answers CPAMI and nothing else on the host moved
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/dashboard      # 401
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/v0/management/auth-files  # 401 without the key, not 404
# 3. the page is the sign-in card
curl -s https://ai.homelab.antimatter-studios.com/dashboard | grep -c 'name="key"'                 # 1
# 4. the whole contract
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke -base https://ai.homelab.antimatter-studios.com/dashboard
#    41 checks, 0 failed
```

Step 2 is the one that proves "overlapping": the gateway keeps `/v0/*` on the
same host, and only `/dashboard` goes to CPAMI.
