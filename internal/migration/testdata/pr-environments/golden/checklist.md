<!-- taito-go config migrate: generated checklist, replaced by the next run -->
# Migration checklist

What is left of the migration to Taito Go: 19 of 19 items are open.
`taito-go config migrate --check` writes this file again. An item about a file leaves the list when the
file is fixed. An item under "Decide" leaves it when you mark it as done here: replace `[ ]` with `[x]`.
Refer to an item by its ID, in backticks after the box, which stays the same between runs.
Guide: https://taitounited.github.io/taito-go/legacy/migrate/

## Edit

- [ ] `call:.github/workflows/pipeline.yaml:deployment-verify` Replace the command 'taito deployment-verify' of the Bash version <!-- call:.github/workflows/pipeline.yaml:deployment-verify -->
  - `.github/workflows/pipeline.yaml:30` `run: taito deployment-verify:${DEPLOY_ENV}`
  - Why: the Go version has no command or task named deployment-verify
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] `call:.github/workflows/pipeline.yaml:build-release` Replace the command 'taito build release' of the Bash version <!-- call:.github/workflows/pipeline.yaml:build-release -->
  - `.github/workflows/pipeline.yaml:33` `run: taito build release:${DEPLOY_ENV}`
  - Why: the build release of the Bash version ran the semantic-release plugin: the npm script release-post:ENV, with a token of the version control exported. The Go version has no command for it: run semantic-release, or the script, as a step of the workflow, with the token that the step needs, as https://taitounited.github.io/taito-go/guides/build-and-release/versioning/ shows
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] `task-scripts-rewrite` Move the package.json scripts of the Bash version into tasks <!-- task-scripts-rewrite -->
  - `package.json:6` `"taito-host-db-deploy": if [ ${taito_env} = 'local' ]; then npm run db-deploy:local; else bash scripts/migrate-job.sh...`
  - `package.json:9` `"taito-host-pr-cleanup": taito down:pr-${PR_NUMBER} && taito db drop:pr-${PR_NUMBER}`
  - Why: their tasks still run them with npm run: each has a condition, a pipe, a setting, a command of the Bash version or scripts run in parallel, which the migration does not turn into the command of a task
  - Do: For each script, write what it runs under its task in taito.yaml, with command and workingDirectory, or as commands with task and parallel steps, and "$@" where the arguments of the task belong; check it with 'taito-go NAME --plan'; then delete the script. A script that the project keeps for itself is renamed without the taito- prefix, and the task runs it under the new name.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#tasks-from-packagejson
- [ ] `source-calls` Change the source files that run the taito command of the Bash version <!-- source-calls -->
  - `scripts/release.mts:4` `const usage = "Usage: release.mts VERSION, or taito release:prod";`
  - `scripts/release.mts:5` `execSync("env taito_mode=ci taito deployment deploy:prod " + process.argv[2]);`
  - Why: the migration edits shell scripts, package.json and GitHub workflows, but not source code or other files, which run taito or name it in a help text all the same
  - Do: Replace taito with taito-go and check each command against the command mapping of the guide, with --plan right after taito-go. A command that asks for confirmation needs --yes where it runs without a terminal. The item goes when no listed file runs taito.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#source-code-that-runs-taito

## Decide

- [ ] `cleanup` Remove what only the Bash version needed <!-- cleanup -->
  - Why: the migration converts the project as it is, so that every command keeps working, and so it keeps what existed only for the Bash version: files and scripts of the project template, tasks that an alias of the Bash version duplicated, and resources that the scripts of the old pipeline created outside Terraform. The tasks test-server list the suites themselves, so nothing reads the test-suites files, and a test.sh that only passes the suite on can go with them; the 'sleep 5' of the remote test tasks waited for the services, which health checks in the Compose file do better; and each got every secret file that the Compose file mounts, also those that its service does not read
  - Do: When the other items are done and the project works, go through the list of the guide and remove what the project does not use, a commit at a time. Check a task with 'taito-go NAME --plan' after changing it. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#remove-what-only-the-bash-version-needed
- [ ] `config-parts` Decide whether to keep taito.yaml as one file or split it into parts <!-- config-parts -->
  - Why: the migration writes one taito.yaml, which has 244 lines here; a section or an environment can also be in a file of its own in .taito, such as .taito/databases.yaml, and which way reads better is up to the people of the project
  - Do: Ask the owner of the project; do not choose for them. To split, wait until 'taito-go config migrate --check' passes, move each chosen section with its key to .taito/SECTION.yaml, and run 'taito-go config validate'. Mark this as done either way.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#one-file-or-parts
- [ ] `database-users:database` Decide who creates the users of the database database in a new environment <!-- database-users:database -->
  - Why: the migration writes the users as users that exist, with passwordSecret of the database and connectPasswordSecret of a role. Taito grants such users their privileges on a database that it creates, and does not create them. In an environment that does not exist yet, 'taito-go environment apply' then creates the database as a user that is not there, and fails; the Bash version created the users as the master user, whose password it asked for
  - Do: To let Taito create them, as 'taito-go database users' does: give roles.manager and roles.app a passwordSecret in place of passwordSecret of the database and connectPasswordSecret, and keep the password of masterUser in a secret that masterPasswordSecret names. If something else creates the users, such as Terraform, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#databases
- [ ] `remote-containers` Add the section of the platform that runs the containers of the remote environments <!-- remote-containers -->
  - Why: status, logs, shell, exec and restart of a remote environment, as in taito-go logs:server:dev, read a kubernetes or cloudRun section, or compose with a host, and the migration found the settings of none: dev has no kubectl, helm or gcp-run plugin and no Compose server
  - Do: If you use those commands, add the section: for Cloud Run, cloudRun with the project, the region and a service for each target. If you do not, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#containers-of-remote-environments
- [ ] `test-tasks` Run the test tasks once against a remote environment <!-- test-tasks -->
  - Why: the tasks test-server stand for 'util test' of the Bash version, which also tagged the image PROJECT-TARGET-tester:latest for the Compose service, passed the test_all_* and test_TARGET_* settings to the container, and exported the secrets of CI/CD to tmp/secrets/ENV. The tasks mount the secrets from ${TAITO_SECRET_FILES} instead, and leave the image and the settings to the Compose file
  - Do: Run 'taito-go test:TARGET:ENV --plan', then without --plan where the images exist. Docker must see the directory of TAITO_SECRET_FILES: run taito-go on the CI runner itself, not in a container that uses the Docker engine of the runner.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#test-suites
- [ ] `ci-workflow` Run the CI/CD workflow once and check it <!-- ci-workflow -->
  - `.github/workflows/pipeline.yaml:8` `taito_image: ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:16` `image: ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:38` `image: ghcr.io/taitounited/taito-cli:ci-gcp`
  - Why: the migration replaces the image of the Bash version with the taito-tools image and renames the commands, but only a run shows that the workflow works. The taito-tools image has taito-go and the tools of its commands, and not Node.js, which the images of the Bash version had: a task that runs a package.json script needs npm where taito-go runs, and a task with secretFiles cannot mount them when taito-go runs in a container and uses the Docker engine of the runner. An action of the project that starts the image with docker run is not edited
  - Do: Run each command of the workflow with --plan on your computer, then push a branch and watch the run. If a step needs npm or mounts secret files, run taito-go on the runner with the GitHub Action (uses: TaitoUnited/taito-go@v1.0.0) instead of in the image, with 'tools: container' and the image as 'tools-image': the tools of the commands then still run in the image, so that you install no Terraform or Cloud SQL proxy on the runner yourself. Mark this as done when the run has passed.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `ci-branch-environment` Check the environment that CI/CD passes from a variable <!-- ci-branch-environment -->
  - `.github/workflows/pipeline.yaml:22` `taito "env-apply:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:23` `taito "db-recreate:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:25` `taito "db-deploy:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:26` `taito "deployment-deploy:${DEPLOY_ENV}" "${IMAGE_TAG}"`
  - `.github/workflows/pipeline.yaml:28` `run: taito "test:server:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:30` `run: taito deployment-verify:${DEPLOY_ENV}`
  - `.github/workflows/pipeline.yaml:33` `run: taito build release:${DEPLOY_ENV}`
  - Why: the Bash version took the name of a Git branch for an environment, and read master and main as prod. The Go version takes only the environments of taito.yaml: with master it fails with 'environment master is not defined', so a production deployment from the master branch would stop
  - Do: Where the variable holds a branch name, map it to the environment before the command, such as with 'case "${BRANCH}" in master|main) DEPLOY_ENV=prod ;; *) DEPLOY_ENV=${BRANCH} ;; esac', and check the result with 'taito-go config explain --env "${DEPLOY_ENV}"'.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `ci-untested-tag` Give the deployments of CI/CD the image tag with -untested themselves <!-- ci-untested-tag -->
  - `.github/workflows/pipeline.yaml:26` `taito "deployment-deploy:${DEPLOY_ENV}" "${IMAGE_TAG}"`
  - Why: ci_exec_build is true in dev and pr-*. There a deployment of the Bash version in CI added -untested to the image tag, unless the tag had it or the file taitoflag_images_exist existed, because the build pushes TAG-untested and the pipeline promotes it to TAG after the tests. The Go version deploys the tag it is given, so the same command would deploy TAG, an image that does not exist yet. 'taito-go config migrate --check' cannot see this: the tag is a value of the run
  - Do: Where the pipeline deploys before it promotes the image, pass the tag with the suffix, such as 'taito-go deploy --env "${DEPLOY_ENV}" --image-tag "${IMAGE_TAG}-untested"', and pass the plain tag where it deploys an image that is promoted already. Check each with --plan. If the pipeline never built with the suffix, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#the-untested-image-tag
- [ ] `ci-gate:ci_exec_test` Decide whether CI/CD runs the test suites and deployment verify <!-- ci-gate:ci_exec_test -->
  - `.github/workflows/pipeline.yaml:28` `run: taito "test:server:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:30` `run: taito deployment-verify:${DEPLOY_ENV}`
  - Why: in CI/CD the Bash version ran the test suites and deployment verify only with ci_exec_test=true, which no environment set, so these steps did nothing. The Go version has no such setting and the migration drops it: the steps now run in every environment whose branch runs the workflow
  - Do: Remove the steps, or keep them where they should run now, with a condition such as 'if: env.ENV == 'dev'' with the variable that holds the environment. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `ci-gate:ci_exec_release` Decide whether CI/CD runs the release of semantic-release (build prepare and build release) <!-- ci-gate:ci_exec_release -->
  - `.github/workflows/pipeline.yaml:33` `run: taito build release:${DEPLOY_ENV}`
  - Why: in CI/CD the Bash version ran the release of semantic-release (build prepare and build release) only with ci_exec_release=true, which no environment set, so these steps did nothing. The Go version has no such setting and the migration drops it: the steps now run in every environment whose branch runs the workflow
  - Do: Remove the steps, or keep them where they should run now, with a condition such as 'if: env.ENV == 'dev'' with the variable that holds the environment. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `docs` Update the documentation that shows commands of the Bash version <!-- docs -->
  - `README.md:3` `Run 'taito start' to start the services. (1 lines)`
  - Why: documentation is prose, which the migration does not rewrite
  - Do: Replace taito with taito-go and check each command against the mapping table of the guide. Most aliases, such as start, logs:server:dev and db connect:dev, stay as they are.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#documentation
- [ ] `bash-references` Update the lines that name the configuration of the Bash version <!-- bash-references -->
  - `README.md:5` `The settings are in taito-config.sh and scripts/taito/main.sh. A script reads`
  - `README.md:6` `the environment from taito_target_env.`
  - Why: step 7 of the guide deletes taito-config.sh and scripts/taito, and the Go version has no taito_env or taito_target_env: a command reads TAITO_ENV, and a setting is under variables or a section of taito.yaml
  - Do: Point each line at taito.yaml, or explain TAITO_ENV and the variables of taito.yaml instead, or remove the line. Mark this as done when the lines are right.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#delete-the-configuration-of-the-bash-version
- [ ] `state-set:taito_mode` Check the reads of taito_mode, which the project sets itself <!-- state-set:taito_mode -->
  - `package.json:4` `"prepare": "if [ \"$taito_mode\" != 'ci' ]; then husky install; fi",`
  - Why: the Go version does not set taito_mode (it was ci in the CI/CD images of the Bash version; read CI, which CI systems set to true); the project sets it in scripts/ci-cleanup.sh:4 and scripts/release.mts:5, so these lines get the value only where that runs first
  - Do: Where a line runs without the setting, such as a script of package.json on a CI runner or a test configuration, change it so that it does not read taito_mode. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `confirm:package.json` Check the commands in package.json that ask for confirmation <!-- confirm:package.json -->
  - `package.json:9` `"taito-host-pr-cleanup": "taito-go down:pr-${PR_NUMBER} && taito-go db drop:pr-${PR_NUMBER}"`
  - Why: the Bash version answered its own questions in CI/CD, and the Go version asks before a command such as 'taito-go down' changes something; without a terminal it fails unless the command has --yes. The migration adds --yes where the file is a CI/CD workflow or sets taito_mode=ci, and cannot tell whether these lines run without a terminal
  - Do: Run each command with --plan right after taito-go to see what it changes. Where it runs without a terminal, as in CI/CD or from another program, add --yes right after the command words, such as 'taito-go db drop:pr-1 --yes'. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#commands-that-ask-for-confirmation

## Delete after verifying

- [ ] `delete:bash-configuration` Delete the configuration of the Bash version <!-- delete:bash-configuration -->
  - Why: nothing reads it after the migration, but 'taito-go config migrate --check' compares the project with it, so it stays until the check passes
  - Do: git rm -r scripts/taito scripts/terraform/gcp-deploy/templates/backend.tfvars scripts/terraform/gcp/templates/backend.tfvars taito-config.sh
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#delete-the-configuration-of-the-bash-version
