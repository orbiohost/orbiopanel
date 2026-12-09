package commands

// starterIndex is put into a document root the agent had to create, so a new
// site answers with a page instead of a 404. It is never written into a
// folder that already existed, so it cannot overwrite anyone's work.
var starterIndex = []byte(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Site ready</title></head>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;line-height:1.5">
<h1>This site is ready</h1>
<p>Upload your files to replace this page.</p>
</body>
</html>
`)
