# The shell that copies the shipped prompts/fragments tree to `dest` and
# overlays each Connector's fragment dir onto it. A store copy is read-only,
# hence the chmod before each overlay: two Connectors may ship into the same
# folder.
{
  lib,
  src,
  connectorFragments,
  dest,
}:
''
  cp -r ${src} ${dest}
''
+ lib.concatMapStrings (c: ''
  chmod -R u+w ${dest}
  cp -r ${c.dir}/. ${dest}/
'') connectorFragments
