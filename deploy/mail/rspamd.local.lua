-- Postfix checks that a signed-in mailbox owns the envelope sender; this
-- checks the From: header people see, against the same list (written by the
-- agent: "address mailbox,mailbox").
local senders = rspamd_config:add_map({
  type = "map",
  url = "/etc/orbiopanel/mail/rspamd/senders.map",
  description = "Addresses each mailbox may send as",
})

rspamd_config:register_symbol({
  name = "ORBIO_FROM_NOT_OWNED",
  type = "prefilter",
  priority = 10,
  callback = function(task)
    local user = task:get_user()
    if not user then
      return
    end
    local from = task:get_from("mime")
    local owners = from and #from == 1 and senders:get_key(from[1].addr:lower())
    for owner in string.gmatch(owners or "", "[^,]+") do
      if owner == user:lower() then
        return
      end
    end
    task:set_pre_result("reject", "The From address is not one of this mailbox's addresses", "orbio")
  end,
})
