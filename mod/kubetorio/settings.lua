-- Kubetorio startup settings. The bridge reads the matching protocol version
-- from /kt-hello and refuses a different major version.

data:extend({
  {
    type = "string-setting",
    name = "kubetorio-protocol-version",
    setting_type = "startup",
    default_value = "1.0",
    allow_blank = false,
    auto_trim = true,
    order = "a[protocol]-a[version]",
  },
})
