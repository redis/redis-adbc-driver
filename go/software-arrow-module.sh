# Copyright (c) 2026 ADBC Drivers Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#         http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Registers and uploads a test module using the verified management API.
# Callers supply api, tls_dir, admin_user, admin_pass and call().
software_arrow_api() {
    call -f --no-insecure --cacert "$tls_dir/ca.pem" "$@"
}

software_install_arrow_module() {
    local package_dir=$1 package_name=$2 required_commands=$3
    local arrow_config="$package_dir/redis-arrow.config.json"
    local arrow_artifact="$package_dir/redis-arrow.zip"
    local arrow_version
    arrow_version=$(jq -er --arg name "$package_name" --argjson required "$required_commands" '
        select(.module_name == $name)
        | select(.semantic_version | test("^[0-9]+\\.[0-9]+\\.[0-9]+$"))
        | (.semantic_version | split(".") | map(tonumber)) as $parts
        | select(.version == ($parts[0] * 10000 + $parts[1] * 100 + $parts[2]))
        | select([.commands[].command_name] as $names
            | $required
            | all(. as $name | $names | index($name) != null))
        | .version' "$arrow_config") || {
        echo 'Arrow fixture requires a package with Redis-style commands and matching semantic/integer versions.' >&2
        exit 1
    }
    test -s "$arrow_artifact"

    local api_v2="${api%/v1}/v2"
    local arrow_module_id
    arrow_module_id=$(software_arrow_api "$api/modules" | jq -r --arg name "$package_name" --argjson version "$arrow_version" '
        [.[] | select(.module_name == $name and .version == $version) | .uid][0] // empty')
    if [ -z "$arrow_module_id" ] || ! software_arrow_api "$api_v2/local/modules/user-defined/artifacts" |
        jq -e --arg name "$package_name" --argjson version "$arrow_version" 'any(.[]; .module_name == $name and .version == $version)' >/dev/null; then
        arrow_module_id=$(
            set -e
            disable_arrow_uploads() {
                software_arrow_api -X PUT "$api/cluster" -d '{"allow_modules_upload":false}' >/dev/null
            }
            uploads_allowed=$(software_arrow_api "$api/cluster" | jq -er '.allow_modules_upload | tostring')
            if [ "$uploads_allowed" = false ]; then
                software_arrow_api -X PUT "$api/cluster" -d '{"allow_modules_upload":true}' >/dev/null
                trap disable_arrow_uploads EXIT
            fi
            if [ -z "$arrow_module_id" ]; then
                arrow_module_id=$(software_arrow_api -X POST "$api_v2/modules/user-defined" \
                    --data-binary "@$arrow_config" | jq -er .uid)
            fi
            curl --silent --show-error --fail --connect-timeout 5 --max-time 60 \
                --cacert "$tls_dir/ca.pem" -u "$admin_user:$admin_pass" \
                -F "module=@$arrow_artifact" "$api_v2/local/modules/user-defined/artifacts" >/dev/null
            if [ "$uploads_allowed" = false ]; then
                disable_arrow_uploads
                trap - EXIT
            fi
            printf '%s\n' "$arrow_module_id"
        )
    fi
    printf '%s\n' "$arrow_module_id"
}
