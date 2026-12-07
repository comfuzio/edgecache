# Kubernetes

EdgeCache runs as a normal Deployment in front of your app's Service. Your Ingress
points at EdgeCache instead of the app.

```
Ingress ─► Service edgecache:80 ─► Pod edgecache:8080 ─► Service app
```

```yaml
apiVersion: v1
kind: Secret
metadata: { name: edgecache }
stringData:
  EC_ADMIN_TOKEN: change-me-long-random
  EC_ASSETS_SECRET: change-me-another-long-random
---
apiVersion: apps/v1
kind: Deployment
metadata: { name: edgecache }
spec:
  replicas: 1
  selector: { matchLabels: { app: edgecache } }
  template:
    metadata: { labels: { app: edgecache } }
    spec:
      securityContext: { runAsNonRoot: true }
      containers:
        - name: edgecache
          image: ghcr.io/comfuzio/edgecache:0.3.0
          ports:
            - { name: http, containerPort: 8080 }
            - { name: admin, containerPort: 9090 }
          env:
            - { name: EC_ORIGIN, value: "http://app.default.svc.cluster.local" }
            - { name: EC_SITE_HOST, value: "example.com" }
            - { name: EC_TRUSTED_PROXIES, value: "10.0.0.0/8" }   # your pod network: believe the ingress
            - { name: EC_MAX_MEMORY_MB, value: "512" }
          envFrom: [{ secretRef: { name: edgecache } }]
          resources:
            requests: { cpu: 100m, memory: 768Mi }
            limits: { memory: 768Mi }
          readinessProbe:
            httpGet: { path: /healthz, port: admin }
          livenessProbe:
            httpGet: { path: /healthz, port: admin }
          securityContext:
            readOnlyRootFilesystem: true
            allowPrivilegeEscalation: false
            capabilities: { drop: [ALL] }
---
apiVersion: v1
kind: Service
metadata: { name: edgecache }
spec:
  selector: { app: edgecache }
  ports: [{ name: http, port: 80, targetPort: http }]
```

- **Don't expose the admin port** through the Service or Ingress. Reach it with
  `kubectl port-forward deploy/edgecache 9090` or from inside the cluster.
- **Replicas:** each pod has its own RAM cache, and a purge has to be sent to every pod
  (for example, one request per pod IP). Start with one replica; EdgeCache serves tens
  of thousands of requests a second on two cores.
- **Ingress:** make sure your ingress controller sends `X-Forwarded-For` and
  `X-Forwarded-Proto` (ingress-nginx and Traefik do), and that `EC_TRUSTED_PROXIES`
  covers the controller pods' addresses.
- **Memory:** set the limit to about 1.5 × `EC_MAX_MEMORY_MB`.
