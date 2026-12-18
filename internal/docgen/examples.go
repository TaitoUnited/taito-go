package docgen

// configExample is the annotated taito.yaml of the configuration overview.
// Tests load it, and every section example, with the configuration loader
// and validate them against the schema.
const configExample = `# yaml-language-server: $schema=https://taitounited.github.io/taito-go/schema/taito.schema.json
version: 1

# Plugins add tasks, commands and workflow steps. Remote plugins are pinned.
plugins:
  - extensions/audit/taito-plugin.yaml
  - path: git+https://github.com/example/taito-plugins.git#v1.4.0:vault
    settings:
      address: https://vault.example.com
    environments: [dev, prod]

# The base configuration is for local development; environments override it.
environments:
  dev:
    compose: null
    databases:
      database:
        port: 5001
        name: my_project_dev
        user: my_project_dev_app
        passwordEnv: null
        passwordSecret: database-password
        proxy:
          local: null
          cloudSQL:
            project: my-project-dev
            region: europe-west1
            instance: common-postgres
    secrets:
      database-password:
        google:
          project: my-project-dev
          name: my-project-dev-database-app
    links:
      app:
        url: https://my-project-dev.example.com
  prod:
    compose: null
    kubernetes:
      context: gke_my-project-prod_europe-west1_common
    plugins:
      vault:
        settings:
          address: https://vault.example.com/prod

# Local databases come from Docker Compose.
databases:
  database:
    dialect: postgres
    host: 127.0.0.1
    port: 6000
    name: my_project_local
    user: my_project_local_app
    passwordEnv: DATABASE_PASSWORD
    migrationsDirectory: database
    proxy:
      local: {}

compose:
  files: [docker-compose.yaml]
  targets:
    server: my-project-server

images:
  server:
    bakeFile: docker-bake.hcl
    bakeTarget: server

kubernetes:
  context: gke_my-project-dev_europe-west1_common
  namespace: my-project
  selector: app.kubernetes.io/part-of=my-project
  targets:
    server:
      selector: app.kubernetes.io/name=server
      controller: deployment/my-project-server

deployments:
  terraform:
    infra:
      directory: terraform
      backendConfigs: [backend.tfvars]
  helm:
    app:
      name: my-project
      chart: helm
      values: [helm/values.yaml]
      install: true
      wait: true
      imageTagValue: image.tag
  workflows:
    deploy:
      - terraform: infra
      - helm: app
    teardown:
      - helm: app
        action: uninstall
      - terraform: infra
        action: destroy
  lifecycle:
    apply: deploy
    destroy: teardown

tasks:
  lint:
    description: Lint the sources
    command: [npm, run, lint]
  seed:
    description: Load development data
    workingDirectory: server
    command: [node, scripts/seed.js]
    secretEnv: [DATABASE_PASSWORD]

links:
  app:
    url: http://localhost:9999
    description: The application
`

// sectionExamples are minimal complete configurations that show one
// section each, by section name.
var sectionExamples = map[string]string{ //nolint:gosec // Example configurations, not credentials.
	"version": `version: 1
`,
	"name": `version: 1
name: shop
kubernetes:
  context: gke_shop-dev_europe-west1_common
  namespace: ${project.name}-${env.name}
tasks:
  report:
    # The task gets the name in TAITO_PROJECT too.
    command: [./scripts/report.sh, "${project.name}"]
`,
	"defaults": `version: 1
name: shop
defaults:
  # The defaults that the projects of the organization share, as a file of
  # the project or pinned like a remote plugin, naming the file after ':':
  # organization: git+https://github.com/example/taito-defaults.git#v3:defaults.yaml
  organization: taito/organization-defaults.yaml
  # The same configuration for every developer: no ~/.taito/defaults.yaml,
  # no taito.user.yaml.
  user: false
`,
	"variables": `version: 1
name: shop
variables:
  # Compose files, tasks and plugins read these as DOMAIN and REPLICAS.
  DOMAIN: localhost:8080
  REPLICAS: 1
  # A value reads other variables, the environment and the project.
  PUBLIC_URL: http://${var.DOMAIN}
  BUCKET: ${project.name}-${env.name}-files
compose:
  files: [docker-compose.yaml]
links:
  app:
    # Settings of taito.yaml read a variable as ${var.NAME}.
    url: ${var.PUBLIC_URL}
environments:
  dev:
    variables:
      DOMAIN: dev.shop.example.com
      PUBLIC_URL: https://${var.DOMAIN}
  prod:
    variables:
      DOMAIN: shop.example.com
      PUBLIC_URL: https://${var.DOMAIN}
      REPLICAS: 3
`,
	"plugins": `version: 1
plugins:
  # A local manifest, relative to the project root
  - extensions/audit/taito-plugin.yaml
  # A git repository at a tag, with the manifest in the vault directory
  - path: git+https://github.com/example/taito-plugins.git#v1.4.0:vault
    settings:
      address: https://vault.example.com
    environments: [dev, prod]
  # An archive pinned by its checksum
  - https://example.com/plugins/notify.tar.gz#sha256=9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
environments:
  dev: {}
  prod: {}
`,
	"environments": `version: 1
plugins:
  - path: git+https://github.com/example/taito-plugins.git#v1.4.0:vault
    settings:
      address: https://vault.example.com
kubernetes:
  context: gke_my-project-dev_europe-west1_common
  namespace: my-project-dev
environments:
  dev: {}
  prod:
    kubernetes:
      context: gke_my-project-prod_europe-west1_common
      namespace: my-project-prod
    plugins:
      vault:
        settings:
          address: https://vault.example.com/prod
  # One environment for each pull request, such as pr-123
  "pr-*":
    extends: dev
    kubernetes:
      namespace: my-project-${env.name}
  # local turns Kubernetes off
  local:
    kubernetes: null
`,
	"databases": `version: 1
databases:
  database:
    dialect: postgres
    host: 127.0.0.1
    port: 5001
    name: my_project_dev
    user: my_project_dev_app
    passwordSecret: database-password
    migrationsDirectory: database
    postgresTLS:
      mode: require
    proxy:
      cloudSQL:
        project: my-project-dev
        region: europe-west1
        instance: common-postgres
  reports:
    dialect: mysql
    host: 127.0.0.1
    port: 3307
    name: reports
    passwordEnv: REPORTS_PASSWORD
    proxy:
      local:
        port: 3307
secrets:
  database-password:
    google:
      project: my-project-dev
      name: my-project-dev-database-app
`,
	"secretDefaults": `version: 1
name: shop
secretDefaults:
  store: file
  file:
    path: secrets/local/${secret.name}
  google:
    project: shop-dev
    name: ${project.name}-${env.name}-${secret.name}
secrets:
  api-key: {}
  database-password:
    generate:
      type: string
  registry-token: {}
environments:
  dev:
    secretDefaults:
      store: google
    secrets:
      registry-token:
        google:
          name: registry-token
  prod:
    secretDefaults:
      store: google
      google:
        project: shop-prod
`,
	"secrets": `version: 1
kubernetes:
  context: gke_my-project-dev_europe-west1_common
  namespace: my-project-dev
secrets:
  registry-token:
    google:
      project: my-project-dev
      name: registry-token
  jwt-secret:
    kubernetes:
      name: my-project-server
      key: JWT_SECRET
`,
	"images": `version: 1
images:
  server:
    bakeFile: docker-bake.hcl
    bakeTarget: server
    promote:
      from: europe-docker.pkg.dev/my-project/images/server:tested
      to: europe-docker.pkg.dev/my-project/images/server:release
  worker:
    bakeFile: docker-bake.hcl
    bakeTarget: worker
    builder: multiarch
`,
	"deployments": `version: 1
kubernetes:
  context: gke_my-project-dev_europe-west1_common
  namespace: my-project-dev
deployments:
  terraform:
    infra:
      directory: terraform
      state: dev.tfstate
      planOptions: [-var-file=dev.tfvars]
      applyOptions: [-var-file=dev.tfvars]
      imageTagVariable: image_tag
  helm:
    app:
      name: my-project
      chart: helm
      values: [helm/values.yaml, helm/dev.yaml]
      install: true
      wait: true
      imageTagValue: image.tag
  workflows:
    deploy:
      - terraform: infra
      - helm: app
      - task: smoke-test
    inspect:
      - terraform: infra
        action: output
      - helm: app
        action: status
    teardown:
      - helm: app
        action: uninstall
      - terraform: infra
        action: destroy
  lifecycle:
    apply: deploy
    info: inspect
    destroy: teardown
tasks:
  smoke-test:
    command: [./scripts/smoke-test.sh]
`,
	"cloudRun": `version: 1
cloudRun:
  project: my-project-dev
  region: europe-north1
  targets:
    web: my-project-web
    api: my-project-api
`,
	"kubernetes": `version: 1
kubernetes:
  context: gke_my-project-dev_europe-west1_common
  namespace: my-project-dev
  selector: app.kubernetes.io/part-of=my-project
  targets:
    web:
      selector: app.kubernetes.io/name=web
      container: web
      controller: deployment/my-project-web
    worker:
      selector: app.kubernetes.io/name=worker
      controller: statefulset/my-project-worker
`,
	"compose": `version: 1
compose:
  projectName: my-project
  files: [docker-compose.yaml, docker-compose.override.yaml]
  targets:
    server: my-project-server
    database: my-project-database
`,
	"tasks": `version: 1
secrets:
  npm-token:
    google:
      project: my-project-dev
      name: npm-token
tasks:
  lint:
    description: Lint the sources
    command: npm run lint && npm run typecheck
  check:
    description: Lint and test at the same time
    deps: [generate]
    commands:
      - parallel:
          - task: lint
          - for: [client, server]
            command: npm test
            workingDirectory: ${ITEM}
  generate:
    internal: true
    command: npm run codegen
  release:
    description: Release a version
    requires:
      - VERSION
      - name: CHANNEL
        values: [stable, beta]
    preconditions:
      - command: git diff --quiet
        message: Commit your changes before a release
    confirm: Release to production?
    command: [node, scripts/release.ts]
  publish:
    description: Publish the client package
    workingDirectory: client
    command: [npm, publish]
    secretRefs:
      NODE_AUTH_TOKEN: npm-token
  report:
    description: Build the coverage report in a container
    image: node:24-alpine
    command: [npm, run, coverage]
    secretEnv: [CODECOV_TOKEN]
`,
	"links": `version: 1
links:
  app:
    url: http://localhost:9999
    description: The application
  docs:
    url: https://github.com/example/my-project/wiki
    description: Project documentation
environments:
  dev:
    links:
      app:
        url: https://my-project-dev.example.com
`,
	"branch": `version: 1
environments:
  dev:
    branch: dev
  prod:
    branch: main
`,
	"promote": `version: 1
environments:
  dev:
    branch: dev
  prod:
    branch: main
    links:
      app:
        url: https://shop.example.com
    promote:
      from: dev
      link: app
      checks:
        - name: Database
          paths: [server/db/]
          confirm: Have you reviewed the migrations and the backups?
        - name: Infrastructure
          paths: [terraform/**, taito.yaml, .taito/**, .github/workflows/*]
          confirm: Is the infrastructure of production applied?
          instructions: |
            Apply it from a clean checkout, then promote again:
              taito-go env apply:prod
      requires:
        githubActions:
          workflow: pipeline.yaml
          job: Release
          idle: true
`,
	"agents": `version: 1
agents:
  allow: [dev, "pr-*"]
  approve: [stag]
  deny: [prod]
  secrets: deny
`,
	"tools": `version: 1
tools:
  image: ghcr.io/example/tools:2026.12
  versions:
    terraform: "1.15"
    helm: "4"
    kubectl: "1.35"
    psql: "18"
`,
	"zone": `version: 1
zone:
  name: my-zone
  provider: gcp
  region: europe-west1
  location: europe-west1-b
  stateBucket: my-zone-state
deployments:
  terraform:
    zone: {directory: terraform}
  workflows:
    provision:
      - terraform: zone
  lifecycle:
    apply: provision
`,
}

// manifestExample is the example of the plugin manifest reference.
const manifestExample = `# yaml-language-server: $schema=https://taitounited.github.io/taito-go/schema/taito-plugin.schema.json
version: 2
name: vault

settings:
  address:
    type: string
    required: true
    description: Address of the Vault server
  roles:
    type: list
    default: [developer]

commands:
  vault login:
    description: Log in to Vault
    run: [./bin/login]

steps:
  - workflow: env apply
    after: secrets.generate
    name: vault.write
    run: [./bin/write-secrets]
    secretEnv: [DATABASE_PASSWORD=database-password]
    when:
      environments: [dev, prod]

hooks:
  - commands: [db connect, db proxy]
    service: [vault, proxy, -port=8250]
    ready:
      port: 8250
      timeout: 10
  - phase: after
    run: [./bin/audit]

providers:
  secretStore:
    vault: [./bin/secret-store]

tasks:
  rotate:
    description: Rotate the Vault tokens of the project
    command: [./bin/rotate]
`
