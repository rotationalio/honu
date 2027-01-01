---
title: Kubernetes
weight: 2
---

This page runs a replica on Kubernetes with the [Honu Helm chart](https://github.com/rotationalio/helm-charts/tree/main/charts/honu). You need a cluster, [kubectl](https://kubernetes.io/docs/tasks/tools/), [Helm](https://helm.sh/docs/intro/install/), `openssl`, and `curl`.

The chart creates a StatefulSet with one pod, a 32 GiB volume for its data, and a Service named `honu` on port 3264.

## Create a certificate

The replica's certificate has to name the Service. Start in a `honu` directory that holds the certificate authority and key from [Create certificates](/quickstart/deploy/#create-certificates), and sign the replica's certificate again with the names of the Service in the `honu` namespace:

```bash
printf '%s\n' \
  "basicConstraints = critical, CA:FALSE" \
  "keyUsage = critical, digitalSignature" \
  "extendedKeyUsage = serverAuth, clientAuth" \
  "subjectAltName = DNS:localhost, DNS:honu, DNS:honu.honu.svc, DNS:honu.honu.svc.cluster.local" > certs/replica.ext
openssl x509 -req -in certs/replica.csr -days 365 -sha256 \
  -CA certs/ca.pem -CAkey certs/ca.key -CAcreateserial \
  -extfile certs/replica.ext -out certs/replica.crt
cat certs/replica.crt certs/ca.pem certs/replica.key > certs/replica.pem
```

## Create the secrets

One secret holds the admin user, and the other holds the certificate chain:

```bash
kubectl create namespace honu

export HONU_AUTH_ADMIN_PASSWORD="$(openssl rand -hex 24)"
kubectl --namespace honu create secret generic honu-admin \
  --from-literal=username=admin \
  --from-literal=password="$HONU_AUTH_ADMIN_PASSWORD"

kubectl --namespace honu create secret generic honu-tls \
  --from-file=chain.pem=certs/replica.pem
```

Save the password somewhere safe, since you need it to connect.

## Install the chart

Save this as `values.yaml`. `honu.region` is required: use the region that your cluster runs in, or `localhost` for a cluster on your own machine.

```yaml
honu:
  region: gcp-us-east-1b
  auth:
    adminUsername:
      secretKeyRef: {name: honu-admin, key: username}
    adminPassword:
      secretKeyRef: {name: honu-admin, key: password}
  tls:
    secretName: honu-tls
```

Add our chart repository, then install version 0.9.0 of the chart:

```bash
helm repo add rotational https://helm.rotational.dev
helm repo update
helm install honu rotational/honu --version 0.9.0 --namespace honu --values values.yaml
kubectl --namespace honu rollout status statefulset/honu
```

Keep the release name `honu`, or change the names in the certificate to match. The chart's [values](https://github.com/rotationalio/helm-charts/blob/main/charts/honu/values.yaml) describe the other settings, such as the size of the volume and an ingress.

## Connect

Programs in the cluster connect to the Service:

```text
honu://admin:<password>@honu.honu.svc.cluster.local:3264/reef?tlsmode=verify&tlscacert=/path/to/ca.pem
```

To connect from your own machine, forward the port and leave the command running:

```bash
kubectl --namespace honu port-forward service/honu 3264:3264
```

In another shell, in the `honu` directory, check that the replica is running:

```bash
curl --cacert certs/ca.pem https://localhost:3264/v1/status
```

Then [create a database](/quickstart/deploy/#create-a-database).

## Operate the replica

- **Logs:** `kubectl --namespace honu logs statefulset/honu`
- **One replica only:** keep `replicaCount: 1`, since Honu does not replicate yet.
- **Certificates:** the replica reads its certificate when it starts. After you replace the secret, run `kubectl --namespace honu rollout restart statefulset/honu`.
- **Upgrade:** `helm repo update`, then `helm upgrade honu rotational/honu --version <version> --namespace honu --values values.yaml`. To upgrade from a 0.5 chart, read the [chart's notes](https://github.com/rotationalio/helm-charts/tree/main/charts/honu) first: the data is not converted.
- **Removal:** `helm uninstall honu --namespace honu` keeps the data volume. Delete its PersistentVolumeClaim to delete the data, which cannot be undone.
