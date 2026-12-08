#!/usr/bin/env bash
# shellcheck disable=SC2034
# Organization defaults, like full-stack-template: only the configuration
# reads default_organization and default_domain_suffix, while the Helm
# values refer to default_alert_email.
default_organization=acme
default_domain_suffix=example.com
default_alert_email=ops@example.com
