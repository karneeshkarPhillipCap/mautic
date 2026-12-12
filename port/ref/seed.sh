#!/usr/bin/env bash
# Creates representative data in the reference instance, mostly through the REST API (basic auth).
# Run it once on a fresh install (./up.sh). It stops if seed data already exists, so it never doubles data.
# The data is deterministic: fixed names, emails and values, and no random input.
#
# Coverage, by storage type:
#   custom columns         2 custom contact fields (ref_plan select, ref_score number) add columns to `leads`
#   serialized arrays      segment filters, form field properties, form actions, campaign event properties,
#                          point and trigger properties, custom field properties, campaign canvas settings
#   per-form results table the form gets its own `form_results_<id>_<alias>` table, filled by public submits
#   relations              companies_leads, lead_lists_leads, lead_tags_xref, campaign_leads, stage changes,
#                          points_change_log, lead_event_log, email_stats, asset downloads, page hits

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

command -v jq >/dev/null || die "jq is required on the host"

AUTH="${ADMIN_USER}:${ADMIN_PASS}"

# api METHOD PATH [JSON]  - prints the response body, fails on HTTP >= 400 with the body as the error.
api() {
    local method="$1" path="$2" body="${3:-}" out code
    out="$(mktemp)"
    if [[ -n "${body}" ]]; then
        code="$(curl -sS -o "${out}" -w '%{http_code}' -u "${AUTH}" -X "${method}" \
            -H 'Content-Type: application/json' -H 'Accept: application/json' \
            --data-binary "${body}" "${API_URL}${path}")"
    else
        code="$(curl -sS -o "${out}" -w '%{http_code}' -u "${AUTH}" -X "${method}" \
            -H 'Accept: application/json' "${API_URL}${path}")"
    fi
    if ((code >= 400)); then
        printf 'API %s %s returned HTTP %s:\n' "${method}" "${path}" "${code}" >&2
        cat "${out}" >&2
        echo >&2
        rm -f "${out}"
        return 1
    fi
    cat "${out}"
    rm -f "${out}"
}

# id_of JSON KEY  - reads .KEY.id from a create response.
id_of() { jq -er --arg k "$2" '.[$k].id' <<<"$1"; }

wait_for_web

log "Check API access"
total="$(api GET '/contacts?limit=1' | jq -r '.total')"
if api GET '/fields/contact?search=ref_plan' | jq -e '.fields | map(select(.alias == "ref_plan")) | length > 0' >/dev/null; then
    die "seed data already exists (field ref_plan). Restore a pre-seed snapshot or reinstall first."
fi
echo "API works. Contacts before seed: ${total}"

log "Categories"
cat_contacts="$(id_of "$(api POST /categories/new '{"title":"Ref Contacts","alias":"ref-contacts","bundle":"global","color":"4e5d9d","description":"Reference category for global items","isPublished":true}')" category)"
cat_email="$(id_of "$(api POST /categories/new '{"title":"Ref Newsletters","alias":"ref-newsletters","bundle":"email","color":"fdb933","isPublished":true}')" category)"
cat_asset="$(id_of "$(api POST /categories/new '{"title":"Ref Downloads","alias":"ref-downloads","bundle":"asset","color":"00b49c","isPublished":true}')" category)"
cat_page="$(id_of "$(api POST /categories/new '{"title":"Ref Pages","alias":"ref-pages","bundle":"page","color":"e57373","isPublished":true}')" category)"
echo "categories: global=${cat_contacts} email=${cat_email} asset=${cat_asset} page=${cat_page}"

log "Tags"
tag_vip="$(id_of "$(api POST /tags/new '{"tag":"ref-vip","description":"VIP contacts"}')" tag)"
tag_trial="$(id_of "$(api POST /tags/new '{"tag":"ref-trial","description":"Trial users"}')" tag)"
tag_newsletter="$(id_of "$(api POST /tags/new '{"tag":"ref-newsletter"}')" tag)"
echo "tags: ${tag_vip} ${tag_trial} ${tag_newsletter}"

log "Stages"
stage_lead="$(id_of "$(api POST /stages/new '{"name":"Ref Lead","weight":10,"description":"New lead","isPublished":true}')" stage)"
stage_mql="$(id_of "$(api POST /stages/new '{"name":"Ref MQL","weight":50,"description":"Marketing qualified","isPublished":true}')" stage)"
stage_customer="$(id_of "$(api POST /stages/new '{"name":"Ref Customer","weight":100,"isPublished":true}')" stage)"
echo "stages: ${stage_lead} ${stage_mql} ${stage_customer}"

log "Custom contact fields (add columns to the leads table)"
api POST /fields/contact/new "$(jq -nc '{
    label: "Ref Plan", alias: "ref_plan", type: "select", group: "core",
    isPublished: true, isListable: true, isPubliclyUpdatable: true,
    properties: {list: [
        {label: "Free", value: "free"},
        {label: "Pro", value: "pro"},
        {label: "Enterprise", value: "enterprise"}
    ]},
    defaultValue: "free"
}')" | jq -r '"field ref_plan id=\(.field.id)"'
api POST /fields/contact/new "$(jq -nc '{
    label: "Ref Score", alias: "ref_score", type: "number", group: "core",
    isPublished: true, isListable: true,
    properties: {roundmode: "4", scale: ""}
}')" | jq -r '"field ref_score id=\(.field.id)"'

log "Companies"
company_acme="$(id_of "$(api POST /companies/new '{"companyname":"Ref Acme GmbH","companyemail":"info@acme.ref.test","companycity":"Berlin","companycountry":"Germany","companywebsite":"https://acme.ref.test","companyindustry":"Technology","companynumber_of_employees":120,"companyannual_revenue":5000000}')" company)"
company_globex="$(id_of "$(api POST /companies/new '{"companyname":"Ref Globex Inc","companyemail":"hello@globex.ref.test","companycity":"Boston","companycountry":"United States","companyindustry":"Manufacturing","companynumber_of_employees":800}')" company)"
echo "companies: ${company_acme} ${company_globex}"

log "50 contacts (batch API)"
contacts_json="$(jq -nc \
    --argjson s1 "${stage_lead}" --argjson s2 "${stage_mql}" --argjson s3 "${stage_customer}" '
    ["Anna","Ben","Clara","David","Eva","Felix","Greta","Hugo","Ines","Jonas"] as $first
    | ["Meyer","Schmidt","Novak","Garcia","Rossi"] as $last
    | ["Berlin","Prague","Boston","Madrid","Rome"] as $city
    | ["Germany","Czech Republic","United States","Spain","Italy"] as $country
    | ["free","pro","enterprise"] as $plan
    | [range(1; 51) as $i
        | ($i - 1) as $n
        | {
            firstname: $first[$n % 10],
            lastname: $last[($n / 10 | floor) % 5],
            email: ("ref.contact\(if $i < 10 then "0" else "" end)\($i)@example.test"),
            city: $city[$n % 5],
            country: $country[$n % 5],
            phone: ("+49 30 5550\(1000 + $i)"),
            # The "company" name links the contact to the company (companies_leads, is_primary=1).
            # Do not send "companies": [id] on create. At the pinned commit it gives HTTP 500
            # (Doctrine ORMInvalidArgumentException: new entity through CompanyLead#lead), because
            # LeadApiController::preSaveEntity() calls modifyCompanies() before the contact is persisted.
            company: (if $i % 2 == 1 then "Ref Acme GmbH" else "Ref Globex Inc" end),
            ref_plan: $plan[$n % 3],
            ref_score: ($i * 7 % 100),
            points: ($i * 3),
            stage: (if $i <= 20 then $s1 elif $i <= 40 then $s2 else $s3 end),
            tags: ([if $i % 5 == 0 then "ref-vip" else empty end,
                    if $i % 3 == 0 then "ref-trial" else empty end,
                    if $i % 2 == 0 then "ref-newsletter" else empty end]),
            ipAddress: ("198.51.100.\($i)")
        }
    ]')"
batch="$(api POST /contacts/batch/new "${contacts_json}")"
jq -r '"created \(.contacts | length) contacts; status codes: \(.statusCodes | group_by(.) | map("\(.[0])x\(length)") | join(","))"' <<<"${batch}"
# The batch call answers 200 or 201 although single contacts can fail. Each must be 201.
jq -e '(.statusCodes | length) == 50 and all(.statusCodes[]; . == 201)' <<<"${batch}" >/dev/null \
    || die "batch contact create failed: $(jq -c '{statusCodes, errors}' <<<"${batch}")"
contact_ids="$(api GET '/contacts?search=ref.contact&limit=100&orderBy=id&orderByDir=asc&minimal=true' | jq -c '[.contacts[] | .id] | sort')"
echo "contact ids: $(jq -r 'length' <<<"${contact_ids}") found"
first_contact="$(jq -r '.[0]' <<<"${contact_ids}")"

log "Segments with filters"
seg_berlin="$(id_of "$(api POST /segments/new "$(jq -nc '{
    name: "Ref Berlin contacts", alias: "ref-berlin", isPublished: true, isGlobal: true,
    description: "City is Berlin",
    filters: [{glue: "and", object: "lead", field: "city", type: "text", operator: "=", properties: {filter: "Berlin"}}]
}')")" list)"
seg_pro="$(id_of "$(api POST /segments/new "$(jq -nc '{
    name: "Ref Pro and Enterprise high score", alias: "ref-pro-high", isPublished: true, isGlobal: true,
    filters: [
        {glue: "and", object: "lead", field: "ref_plan", type: "select", operator: "in", properties: {filter: ["pro","enterprise"]}},
        {glue: "and", object: "lead", field: "ref_score", type: "number", operator: "gte", properties: {filter: "30"}}
    ]
}')")" list)"
seg_vip="$(id_of "$(api POST /segments/new "$(jq -nc --argjson vip "${tag_vip}" --argjson trial "${tag_trial}" '{
    name: "Ref VIP or trial with points", alias: "ref-vip-trial", isPublished: true, isGlobal: false,
    filters: [
        {glue: "and", object: "lead", field: "tags", type: "tags", operator: "in", properties: {filter: [($vip|tostring), ($trial|tostring)]}},
        {glue: "and", object: "lead", field: "points", type: "number", operator: "gt", properties: {filter: "10"}},
        {glue: "or", object: "company", field: "companycity", type: "text", operator: "=", properties: {filter: "Boston"}}
    ]
}')")" list)"
echo "segments: ${seg_berlin} ${seg_pro} ${seg_vip}"

log "Asset (local file uploaded through the files API)"
asset_src="$(mktemp --suffix=.txt)"
printf 'Mautic reference asset.\nThis file is part of the parity seed data.\n' > "${asset_src}"
upload="$(curl -fsS -u "${AUTH}" -F "file=@${asset_src};type=text/plain;filename=ref-guide.txt" "${API_URL}/files/media/new")"
rm -f "${asset_src}"
asset_file="$(jq -er '.file.name' <<<"${upload}")"
asset_json="$(api POST /assets/new "$(jq -nc --arg f "${asset_file}" --argjson c "${cat_asset}" '{
    title: "Ref Product Guide", storageLocation: "local", file: $f,
    category: $c, isPublished: true, description: "Reference download"
}')")"
asset_id="$(id_of "${asset_json}" asset)"
# 8.x assets have a UUID download URL (/asset/<uuid>) and no alias, so the legacy /asset/<id>:<alias> URL gives 404.
asset_url="$(jq -er '.asset.downloadUrl' <<<"${asset_json}")"
echo "asset: ${asset_id} (${asset_file}) ${asset_url}"

log "Email (template email)"
email_id="$(id_of "$(api POST /emails/new "$(jq -nc --argjson c "${cat_email}" '{
    name: "Ref Welcome Email", subject: "Welcome {contactfield=firstname}", emailType: "template",
    fromName: "Mautic Reference", fromAddress: "admin@mautic.test", isPublished: true, category: $c,
    customHtml: "<!DOCTYPE html><html><body><h1>Hello {contactfield=firstname|there}</h1><p>Your plan: {contactfield=ref_plan}</p><p><a href=\"https://example.test/pricing\">See pricing</a></p>{unsubscribe_text}</body></html>",
    plainText: "Hello {contactfield=firstname|there}. Your plan: {contactfield=ref_plan}."
}')")" email)"
echo "email: ${email_id}"

log "Landing page"
page_id="$(id_of "$(api POST /pages/new "$(jq -nc --argjson c "${cat_page}" '{
    title: "Ref Landing Page", alias: "ref-landing", isPublished: true, category: $c,
    metaDescription: "Reference landing page", template: "blank",
    customHtml: "<!DOCTYPE html><html><head><title>Ref Landing</title></head><body><h1>Reference landing page</h1><p>{form=FORMID}</p></body></html>"
}')")" page)"
echo "page: ${page_id}"

log "Form with fields and actions"
form_json="$(api POST /forms/new "$(jq -nc --argjson vip "${tag_vip}" --argjson seg "${seg_berlin}" --argjson email "${email_id}" '{
    name: "Ref Contact Us", alias: "refcontact", formType: "standalone", isPublished: true,
    description: "Reference form", postAction: "message", postActionProperty: "Thanks!",
    fields: [
        {label: "First name", alias: "firstname", type: "text", mappedObject: "contact", mappedField: "firstname", showLabel: true, order: 1},
        {label: "Email", alias: "email", type: "email", mappedObject: "contact", mappedField: "email", isRequired: true, showLabel: true, order: 2},
        {label: "Plan", alias: "plan", type: "select", mappedObject: "contact", mappedField: "ref_plan", order: 3,
            properties: {syncList: 0, multiple: 0, list: {list: [{label: "Free", value: "free"}, {label: "Pro", value: "pro"}, {label: "Enterprise", value: "enterprise"}]}}},
        {label: "Topics", alias: "topics", type: "checkboxgrp", order: 4,
            properties: {list: {list: [{label: "Email", value: "email"}, {label: "Campaigns", value: "campaigns"}, {label: "Forms", value: "forms"}]}}},
        {label: "Message", alias: "message", type: "textarea", order: 5},
        {label: "Submit", alias: "submit", type: "button", order: 6}
    ],
    actions: [
        {name: "Tag as VIP", type: "lead.changetags", order: 1, properties: {add_tags: [$vip], remove_tags: []}},
        {name: "Add 5 points", type: "lead.pointschange", order: 2, properties: {operator: "plus", points: 5}},
        {name: "Add to Berlin segment", type: "lead.changelist", order: 3, properties: {addToLists: [$seg], removeFromLists: []}},
        {name: "Send welcome email", type: "email.send.lead", order: 4, properties: {email: $email}}
    ]
}')")"
form_id="$(id_of "${form_json}" form)"
echo "form: ${form_id} fields=$(jq '.form.fields | length' <<<"${form_json}") actions=$(jq '.form.actions | length' <<<"${form_json}")"
api PATCH "/pages/${page_id}/edit" "$(jq -nc --arg f "${form_id}" '{customHtml: ("<!DOCTYPE html><html><head><title>Ref Landing</title></head><body><h1>Reference landing page</h1><p>{form=" + $f + "}</p></body></html>")}')" >/dev/null

log "Point actions and a point trigger"
# The API create form has no "properties" field, because the point has no type yet when the form is built
# (PointType adds "properties" only for a known type). So create the point first, then PATCH its properties.
add_point() {
    local create="$1" props="$2" id
    id="$(id_of "$(api POST /points/new "${create}")" point)"
    api PATCH "/points/${id}/edit" "{\"properties\":${props}}" | jq -r '"point \(.point.id) \(.point.type) properties=\(.point.properties | tojson)"'
}
add_point '{"name":"Ref form submit +10","type":"form.submit","delta":10,"isPublished":true}' \
    "$(jq -nc --argjson f "${form_id}" '{forms: [$f]}')"
add_point '{"name":"Ref asset download +5","type":"asset.download","delta":5,"isPublished":true}' \
    "$(jq -nc --argjson a "${asset_id}" '{assets: [$a]}')"
add_point '{"name":"Ref URL hit +2","type":"url.hit","delta":2,"isPublished":true}' \
    '{"page_url":"*ref-landing*","page_hits":1,"accumulative_time_unit":"H","accumulative_time":0,"returns_within_unit":"H","returns_within":0,"returns_after_unit":"H","returns_after":0}'
# Trigger and campaign events store add_tags as given; LeadModel::modifyTags() matches tag names, so use names here.
api POST /points/triggers/new "$(jq -nc --argjson st "${stage_mql}" '{
    name: "Ref 100 points to MQL", points: 100, color: "f4b400", isPublished: true, triggerExistingLeads: false,
    events: [
        {name: "Move to MQL", type: "lead.changestage", order: 1, properties: {stage: $st}},
        {name: "Tag trial", type: "lead.changetags", order: 2, properties: {add_tags: ["ref-trial"], remove_tags: []}}
    ]
}')" | jq -r '"point trigger \(.trigger.id) events=\(.trigger.events | length)"'

log "Campaign with a decision and actions"
campaign_payload="$(jq -nc --argjson seg "${seg_berlin}" --argjson email "${email_id}" --argjson st "${stage_customer}" '{
    name: "Ref Onboarding", description: "Reference campaign", isPublished: true, allowRestart: false,
    lists: [{id: $seg}],
    forms: [],
    events: [
        {id: "new_1", name: "Send welcome", type: "email.send", eventType: "action", order: 1,
         properties: {email: $email, email_type: "marketing", priority: 2, attempts: 3},
         triggerMode: "immediate", triggerInterval: 0, triggerIntervalUnit: "d",
         parent: null, decisionPath: null, children: ["new_2"]},
        {id: "new_2", name: "Opened welcome?", type: "email.open", eventType: "decision", order: 2,
         properties: [], triggerMode: null, triggerInterval: 0, triggerIntervalUnit: null,
         parent: "new_1", decisionPath: null, children: ["new_3", "new_4"]},
        {id: "new_3", name: "Tag newsletter", type: "lead.changetags", eventType: "action", order: 3,
         properties: {add_tags: ["ref-newsletter"], remove_tags: []},
         triggerMode: "immediate", triggerInterval: 0, triggerIntervalUnit: "d",
         parent: "new_2", decisionPath: "yes", children: []},
        {id: "new_4", name: "Change stage", type: "stage.change", eventType: "action", order: 3,
         properties: {stage: $st},
         triggerMode: "interval", triggerInterval: 3, triggerIntervalUnit: "d",
         parent: "new_2", decisionPath: "no", children: []},
        {id: "new_5", name: "Add 20 points", type: "lead.changepoints", eventType: "action", order: 1,
         properties: {points: 20},
         triggerMode: "immediate", triggerInterval: 0, triggerIntervalUnit: "d",
         parent: null, decisionPath: null, children: []}
    ],
    canvasSettings: {
        nodes: [
            {id: "lists", positionX: "500", positionY: "50"},
            {id: "new_1", positionX: "400", positionY: "180"},
            {id: "new_2", positionX: "400", positionY: "320"},
            {id: "new_3", positionX: "250", positionY: "460"},
            {id: "new_4", positionX: "550", positionY: "460"},
            {id: "new_5", positionX: "700", positionY: "180"}
        ],
        connections: [
            {sourceId: "lists", targetId: "new_1", anchors: {source: "leadsource", target: "top"}},
            {sourceId: "lists", targetId: "new_5", anchors: {source: "leadsource", target: "top"}},
            {sourceId: "new_1", targetId: "new_2", anchors: {source: "bottom", target: "top"}},
            {sourceId: "new_2", targetId: "new_3", anchors: {source: "yes", target: "top"}},
            {sourceId: "new_2", targetId: "new_4", anchors: {source: "no", target: "top"}}
        ]
    }
}')"
campaign_id="$(id_of "$(api POST /campaigns/new "${campaign_payload}")" campaign)"
echo "campaign: ${campaign_id}"

log "Notes on the first contact"
api POST /notes/new "$(jq -nc --argjson l "${first_contact}" '{lead: $l, type: "general", text: "Reference note: called about the Pro plan."}')" | jq -r '"note \(.note.id)"'

log "Rebuild segments and run the campaign (console)"
console mautic:segments:update
console mautic:campaigns:update --campaign-id=0 # see up.sh
console mautic:campaigns:trigger

log "Public activity: form submissions, page hit, asset download"
# These go through the public endpoints, as a browser would. They fill the per-form results table,
# page_hits, asset_downloads and the form submit point action.
submit_form() {
    local email="$1" first="$2" plan="$3"
    curl -fsS -o /dev/null -A 'Mozilla/5.0 (X11; Linux x86_64) RefSeed/1.0' \
        --form-string "mauticform[formId]=${form_id}" \
        --form-string "mauticform[formName]=refcontact" \
        --form-string "mauticform[return]=" \
        --form-string "mauticform[firstname]=${first}" \
        --form-string "mauticform[email]=${email}" \
        --form-string "mauticform[plan]=${plan}" \
        --form-string "mauticform[topics][]=email" \
        --form-string "mauticform[topics][]=forms" \
        --form-string "mauticform[message]=Hello from ${first}" \
        --form-string "mauticform[messenger]=1" \
        "${SITE_URL}/form/submit?formId=${form_id}"
}
submit_form ref.contact01@example.test Anna pro
submit_form ref.contact02@example.test Ben enterprise
submit_form ref.form.lead@example.test Zoe free
# A rejected submit (validation error) still answers 200, with "success":0 in the page.
# The DB shows whether all three were stored.
form_rows="$(db_root -N "${DB_NAME}" -e "SELECT COUNT(*) FROM form_submissions WHERE form_id = ${form_id}")"
[[ "${form_rows}" == "3" ]] || die "form ${form_id}: ${form_rows} submissions stored, want 3"
curl -fsS -o /dev/null -A 'Mozilla/5.0 (X11; Linux x86_64) RefSeed/1.0' "${SITE_URL}/ref-landing"
curl -fsS -o /dev/null -A 'Mozilla/5.0 (X11; Linux x86_64) RefSeed/1.0' "${asset_url}"

log "Send the email to one contact (API)"
api POST "/emails/${email_id}/contact/${first_contact}/send" | jq -c .

log "Run the cron jobs again so the new activity is processed"
console mautic:segments:update
console mautic:campaigns:update --campaign-id=0 # see up.sh
console mautic:campaigns:trigger
console mautic:messages:send

log "Summary"
db_root -t "${DB_NAME}" -e "
SELECT 'leads' t, COUNT(*) n FROM leads
UNION ALL SELECT 'companies', COUNT(*) FROM companies
UNION ALL SELECT 'companies_leads', COUNT(*) FROM companies_leads
UNION ALL SELECT 'lead_fields (custom)', COUNT(*) FROM lead_fields WHERE alias IN ('ref_plan','ref_score')
UNION ALL SELECT 'lead_lists', COUNT(*) FROM lead_lists
UNION ALL SELECT 'lead_lists_leads', COUNT(*) FROM lead_lists_leads
UNION ALL SELECT 'lead_tags', COUNT(*) FROM lead_tags
UNION ALL SELECT 'lead_tags_xref', COUNT(*) FROM lead_tags_xref
UNION ALL SELECT 'categories', COUNT(*) FROM categories
UNION ALL SELECT 'stages', COUNT(*) FROM stages
UNION ALL SELECT 'lead_stages_change_log', COUNT(*) FROM lead_stages_change_log
UNION ALL SELECT 'points', COUNT(*) FROM points
UNION ALL SELECT 'point_triggers', COUNT(*) FROM point_triggers
UNION ALL SELECT 'point_trigger_events', COUNT(*) FROM point_trigger_events
UNION ALL SELECT 'lead_points_change_log', COUNT(*) FROM lead_points_change_log
UNION ALL SELECT 'forms', COUNT(*) FROM forms
UNION ALL SELECT 'form_fields', COUNT(*) FROM form_fields
UNION ALL SELECT 'form_actions', COUNT(*) FROM form_actions
UNION ALL SELECT 'form_submissions', COUNT(*) FROM form_submissions
UNION ALL SELECT 'pages', COUNT(*) FROM pages
UNION ALL SELECT 'page_hits', COUNT(*) FROM page_hits
UNION ALL SELECT 'emails', COUNT(*) FROM emails
UNION ALL SELECT 'email_stats', COUNT(*) FROM email_stats
UNION ALL SELECT 'assets', COUNT(*) FROM assets
UNION ALL SELECT 'asset_downloads', COUNT(*) FROM asset_downloads
UNION ALL SELECT 'campaigns', COUNT(*) FROM campaigns
UNION ALL SELECT 'campaign_events', COUNT(*) FROM campaign_events
UNION ALL SELECT 'campaign_leads', COUNT(*) FROM campaign_leads
UNION ALL SELECT 'campaign_lead_event_log', COUNT(*) FROM campaign_lead_event_log
UNION ALL SELECT 'lead_notes', COUNT(*) FROM lead_notes;
"
results_table="$(db_root -N "${DB_NAME}" -e "SHOW TABLES LIKE 'form_results_${form_id}_%'")"
[[ -n "${results_table}" ]] || die "form ${form_id}: per-form results table is missing"
echo "per-form results table: ${results_table}"
db_root -t "${DB_NAME}" -e "SELECT * FROM \`${results_table}\`"
result_rows="$(db_root -N "${DB_NAME}" -e "SELECT COUNT(*) FROM \`${results_table}\`")"
[[ "${result_rows}" == "3" ]] || die "${results_table}: ${result_rows} rows, want 3"
db_root -t "${DB_NAME}" -e "SELECT id, email, ref_plan, ref_score, points FROM leads WHERE email LIKE 'ref.%' ORDER BY id LIMIT 5"

echo "Seed done."
