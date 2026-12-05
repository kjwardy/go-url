# Kubernetes

This example deploys one go-url replica behind an Ingress and connects it to an externally managed PostgreSQL service. Use a private, reachable database endpoint with backups and network access restricted to the cluster. The application image does not include PostgreSQL, and the example intentionally does not deploy a database inside Kubernetes. See the [database connectivity notes](README.md#configuration) for schema permissions and the lack of native PostgreSQL TLS configuration.

Replace `go.example.com`, the image tag, the database endpoint, and the TLS secret name with values for your cluster. The Ingress example assumes an installed Ingress controller that recognizes `ingressClassName: nginx`; adjust the class and annotations for your controller. The controller must have a TLS certificate provisioned in the named Kubernetes Secret.

Create `go-url.yaml`:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: go-url
data:
  HOSTS: "go.example.com"
  APP_URI: "https://go.example.com"
  PORT: "1323"
  POSTGRES_ADDR: "postgres.example.internal:5432"
  POSTGRES_DATABASE: "go"
  POSTGRES_USER: "go_url"
  JSON_LOGS: "true"
---
apiVersion: v1
kind: Secret
metadata:
  name: go-url
type: Opaque
stringData:
  POSTGRES_PASS: "replace-with-a-unique-password"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: go-url
spec:
  replicas: 1
  selector:
    matchLabels:
      app: go-url
  template:
    metadata:
      labels:
        app: go-url
    spec:
      containers:
        - name: app
          image: kjwardy/go-url:<version>
          imagePullPolicy: IfNotPresent
          ports:
            - name: http
              containerPort: 1323
          envFrom:
            - configMapRef:
                name: go-url
          env:
            - name: POSTGRES_PASS
              valueFrom:
                secretKeyRef:
                  name: go-url
                  key: POSTGRES_PASS
          startupProbe:
            httpGet:
              path: /health
              port: http
            periodSeconds: 5
            failureThreshold: 30
          readinessProbe:
            httpGet:
              path: /health
              port: http
            periodSeconds: 10
            timeoutSeconds: 2
            failureThreshold: 3
          livenessProbe:
            httpGet:
              path: /health
              port: http
            periodSeconds: 20
            timeoutSeconds: 2
            failureThreshold: 3
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              cpu: "1"
              memory: 512Mi
---
apiVersion: v1
kind: Service
metadata:
  name: go-url
spec:
  type: ClusterIP
  selector:
    app: go-url
  ports:
    - name: http
      port: 80
      targetPort: http
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: go-url
spec:
  ingressClassName: nginx
  tls:
    - hosts:
        - go.example.com
      secretName: go-url-tls
  rules:
    - host: go.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: go-url
                port:
                  number: 80
```

The `stringData` password is a placeholder for illustration only. Replace it with a strong value before applying, and do not commit real credentials in manifests. Kubernetes Secrets are base64-encoded in API representations, not encrypted by base64; enable encryption at rest and restrict RBAC, or populate the Secret from your organization's external secret manager. A production workflow can create the Secret without putting it in a manifest:

```sh
kubectl create secret generic go-url \
  --from-literal=POSTGRES_PASS='replace-with-a-unique-password'
```

If using that command, remove the `Secret` resource from `go-url.yaml`. Apply the remaining resources and check rollout status:

```sh
kubectl apply -f go-url.yaml
kubectl rollout status deployment/go-url
kubectl get pods,service,ingress
```

The Ingress controller terminates TLS using `go-url-tls` and routes HTTP to the cluster-internal Service. Keep the Service `ClusterIP`; do not expose the app with a public NodePort or LoadBalancer in addition to the Ingress. Restrict network egress so the pod can reach only required services, including the PostgreSQL endpoint.

The probes use `GET /health`. It responds when the HTTP handler is running but does not check ongoing database health; startup will fail if the app cannot initialize its database connection. Set resource requests and limits based on observed production usage. The example uses one replica; if you scale out, use the same `SESSION_TOKEN` on every replica when authentication is enabled. PostgreSQL stores sessions in the shared database.

For configuration, see the [environment reference](README.md#configuration) and the [authentication overview](../authentication/README.md). If using forwarded client IPs for authentication restrictions, enable forwarded-IP handling only behind trusted proxies and set the trusted proxy count correctly.

For a non-Kubernetes-specific reverse proxy example, see [Reverse proxy and TLS](README.md#reverse-proxy-and-tls).
