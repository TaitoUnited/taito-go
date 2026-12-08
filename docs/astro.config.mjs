// @ts-check
import process from 'node:process';

import { defineConfig } from 'astro/config';
import { unified } from '@astrojs/markdown-remark';
import starlight from '@astrojs/starlight';
import starlightLinksValidator from 'starlight-links-validator';
import starlightLlmsTxt from 'starlight-llms-txt';

import remarkBaseLinks from './src/plugins/remark-base-links.mjs';

// The site can be hosted anywhere: set DOCS_SITE and DOCS_BASE at build time.
const site = process.env.DOCS_SITE ?? 'https://taitounited.github.io';
const base = process.env.DOCS_BASE ?? '/taito-go';

// Absolute URL of the docs root, for the links in llms.txt.
const docsUrl = `${site.replace(/\/$/, '')}${base.replace(/\/$/, '')}/`;

const description =
  'Taito CLI is an extensible toolkit for DevOps and NoOps: one set of commands for local development, environments, databases, secrets and deployments across cloud providers.';

export default defineConfig({
  site,
  base,
  trailingSlash: 'always',

  // unified (remark) instead of the default processor, for remarkBaseLinks.
  markdown: {
    processor: unified({ remarkPlugins: [[remarkBaseLinks, { base }]] }),
  },

  integrations: [
    starlight({
      title: 'Taito CLI',
      description,
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/TaitoUnited/taito-go',
        },
      ],
      editLink: {
        baseUrl: 'https://github.com/TaitoUnited/taito-go/edit/main/docs/',
      },
      lastUpdated: true,
      pagination: true,
      // Geist for body text and Geist Pixel for headings; custom.css applies
      // them and sets the brand colours.
      customCss: [
        '@fontsource-variable/geist',
        '@fontsource/geist-pixel',
        './src/keycap/keycap.css',
        './src/styles/custom.css',
      ],
      // Markdown version of each page: a head link and the "Copy page" and
      // "View as Markdown" controls under the title (src/pages/[...slug].md.ts).
      // The keycap logos (src/keycap/): the "taito" word as the site title, a
      // single key in the hero, and the key sound picker before the theme
      // picker.
      components: {
        Head: './src/components/Head.astro',
        Hero: './src/components/Hero.astro',
        PageTitle: './src/components/PageTitle.astro',
        SiteTitle: './src/components/SiteTitle.astro',
        ThemeSelect: './src/components/ThemeSelect.astro',
      },
      plugins: [
        // Content links are root-relative (`/guides/…/`) and checked; only the
        // landing page uses page-relative links, because its hero and cards
        // cannot go through remarkBaseLinks.
        starlightLinksValidator({ errorOnRelativeLinks: false }),
        starlightLlmsTxt({
          projectName: 'Taito CLI',
          description,
          details: [
            'These docs describe the Go version of Taito CLI. The command is `taito`, and a project is configured in `taito.yaml` at its root. The Bash version (Taito CLI 1.x, `taito-config.sh`) is documented separately.',
            'Notes for agents:',
            [
              '- Global options (`--env`, `--plan`, `--output`, `--verbose`) go after the command words, as in `taito links --env dev`; they also work before them (`taito --env dev links`), but any other option before the command words sends the command to the Taito CLI 1.x compatibility runtime. For commands that pass arguments on (`task run`, `compose exec`, `compose run`, `kubernetes exec`, `database migrate`), they go before the target; `--plan`, or `--env` with a declared environment, after the target is refused (exit status 2), and a `--` before the target passes everything after it on unchanged.',
              '- Environments must be declared under `environments` in `taito.yaml`. Discover a project with `taito --help`, `taito COMMAND --help`, `taito config explain --env NAME`, `taito config validate` and `taito doctor`; preview with `--plan` before running commands that change an environment.',
              `- JSON Schema of taito.yaml: ${docsUrl}schema/taito.schema.json. JSON Schema of plugin manifests (taito-plugin.yaml): ${docsUrl}schema/taito-plugin.schema.json.`,
              `- Every command is in the CLI reference (${docsUrl}reference/cli/) and every taito.yaml setting in the configuration reference (${docsUrl}reference/config/). Start with the guides for tasks and the concepts for the model.`,
              `- Every page has a Markdown version: add \`.md\` to its path without the trailing slash, such as ${docsUrl}guides/ai-agents.md. See ${docsUrl}guides/ai-agents/ for how to use Taito in an agent.`,
            ].join('\n'),
          ].join('\n\n'),
          optionalLinks: [
            {
              label: 'taito.yaml JSON Schema',
              url: `${docsUrl}schema/taito.schema.json`,
              description:
                'validates and documents every setting of taito.yaml',
            },
            {
              label: 'taito-plugin.yaml JSON Schema',
              url: `${docsUrl}schema/taito-plugin.schema.json`,
              description: 'validates and documents plugin manifests',
            },
          ],
          customSets: [
            {
              label: 'Guides',
              paths: [
                'index',
                'start/**',
                'concepts/**',
                'guides/**',
                'providers/**',
              ],
              description:
                'getting started, concepts, task-oriented guides (including using Taito with AI agents) and cloud provider pages',
            },
            {
              label: 'Reference',
              paths: ['reference/**'],
              description:
                'every CLI command and global option, every taito.yaml section and setting, the plugin manifest, the plugin catalogue, exit codes and the glossary',
            },
            {
              label: 'Extending',
              paths: ['extend/**', 'legacy/**'],
              description:
                'project tasks, plugins, the extension SDK, and migrating from Taito CLI 1.x',
            },
            {
              label: 'Tutorial',
              paths: ['tutorial/**'],
              description:
                'a hands-on course that takes one example project from local development to production',
            },
          ],
          promote: ['index', 'start/**', 'concepts/**'],
          demote: ['tutorial/**', 'legacy/**'],
          exclude: ['contributing/**'],
        }),
      ],
      sidebar: [
        {
          label: 'Start here',
          items: [
            'start/what-is-taito',
            'start/installation',
            'start/quick-start',
            'start/first-remote-environment',
            'start/command-line-basics',
          ],
        },
        {
          label: 'Concepts',
          items: [
            'concepts/projects-and-taito-yaml',
            'concepts/environments',
            'concepts/targets',
            'concepts/zones',
            'concepts/providers-and-plugins',
            'concepts/secrets',
            'concepts/containers-and-tools',
          ],
        },
        {
          label: 'Guides',
          items: [
            {
              label: 'Configure a project',
              items: [
                'guides/configure/write-taito-yaml',
                'guides/configure/environment-overrides',
                'guides/configure/user-and-organization-defaults',
                'guides/configure/validate-and-explain',
              ],
            },
            {
              label: 'Local development',
              collapsed: true,
              items: [
                'guides/local-development/start-and-stop',
                'guides/local-development/logs-shell-exec',
                'guides/local-development/copy-files',
                'guides/local-development/recreate-and-clean-up',
              ],
            },
            {
              label: 'Environments',
              collapsed: true,
              items: [
                'guides/environments/create',
                'guides/environments/inspect',
                'guides/environments/destroy',
              ],
            },
            {
              label: 'Databases',
              collapsed: true,
              items: [
                'guides/databases/connect',
                'guides/databases/dump-import-restore',
                'guides/databases/create-drop-recreate',
                'guides/databases/migrations',
                'guides/databases/users-and-roles',
                'guides/databases/tls-and-proxies',
              ],
            },
            {
              label: 'Secrets',
              collapsed: true,
              items: [
                'guides/secrets/read-and-write',
                'guides/secrets/generated-secrets',
                'guides/secrets/secret-stores',
              ],
            },
            {
              label: 'Build and release',
              collapsed: true,
              items: [
                'guides/build-and-release/build-images',
                'guides/build-and-release/promote-images',
                'guides/build-and-release/load-images',
                'guides/build-and-release/versioning',
              ],
            },
            {
              label: 'Deploy',
              collapsed: true,
              items: [
                'guides/deploy/workflows',
                'guides/deploy/helm',
                'guides/deploy/terraform',
                'guides/deploy/cloud-run',
                'guides/deploy/kubernetes',
              ],
            },
            {
              label: 'CI/CD',
              collapsed: true,
              items: [
                'guides/ci-cd/overview',
                'guides/ci-cd/github-actions',
                'guides/ci-cd/gitlab-bitbucket-azure',
                'guides/ci-cd/google-cloud-build',
                'guides/ci-cd/jenkins',
                'guides/ci-cd/secrets-and-registries',
              ],
            },
            {
              label: 'Infrastructure zones',
              collapsed: true,
              items: [
                'guides/zones/create',
                'guides/zones/maintain',
                'guides/zones/monitoring',
                'guides/zones/backup-and-recovery',
              ],
            },
            'guides/links-and-tools/links',
            'guides/troubleshooting',
            'guides/ai-agents',
          ],
        },
        {
          label: 'Cloud providers and platforms',
          collapsed: true,
          items: [
            'providers/google-cloud',
            'providers/google-cloud-run',
            'providers/aws',
            'providers/azure',
            'providers/digitalocean',
            'providers/kubernetes',
            'providers/openshift',
            'providers/docker-compose',
            'providers/linux-ssh',
          ],
        },
        {
          label: 'Extend Taito',
          collapsed: true,
          items: [
            'extend/tasks',
            'extend/plugins',
            'extend/plugin-settings',
            'extend/remote-plugins',
            'extend/sdk',
            'extend/testing-plugins',
            'extend/templates',
          ],
        },
        {
          label: 'Legacy version',
          collapsed: true,
          items: ['legacy/taito-cli-1', 'legacy/migrate'],
        },
        {
          label: 'Reference',
          collapsed: true,
          items: [
            {
              label: 'CLI commands',
              collapsed: true,
              items: [{ autogenerate: { directory: 'reference/cli' } }],
            },
            {
              label: 'taito.yaml',
              collapsed: true,
              items: [{ autogenerate: { directory: 'reference/config' } }],
            },
            'reference/plugin-catalogue',
            'reference/exit-codes',
            'reference/glossary',
          ],
        },
        {
          label: 'Tutorial',
          collapsed: true,
          items: [
            'tutorial/01-start-a-new-project',
            'tutorial/02-local-development',
            'tutorial/03-version-control',
            'tutorial/04-remote-environments',
            'tutorial/05-configuration-and-secrets',
            'tutorial/06-databases-and-files',
            'tutorial/07-cloud-services-and-terraform',
            'tutorial/08-production-setup',
            'tutorial/09-running-in-production',
            'tutorial/10-custom-tasks-and-plugins',
            'tutorial/11-zones',
          ],
        },
        {
          label: 'Contributing',
          collapsed: true,
          items: [
            'contributing/architecture',
            'contributing/development-setup',
            'contributing/testing',
            'contributing/writing-documentation',
            'contributing/release-process',
          ],
        },
      ],
    }),
  ],
});
