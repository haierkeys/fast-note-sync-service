# Setting history

Setting history is independent of note history. It records the latest eight distinct consecutive versions of each synced setting by default, including plugin files.

```yaml
app:
  setting-history-enabled: true
  setting-history-keep-versions: 8
```

Set `setting-history-enabled` to `false` to stop recording new snapshots without erasing existing ones. Set `setting-history-keep-versions` to `0` for unlimited retention. A lower positive limit takes effect as each setting is written. The admin configuration API exposes the same settings as `settingHistoryEnabled` and `settingHistoryKeepVersions`. Restart the service after saving configuration changes.

New snapshots store the full text in the tenant's setting database. Consecutive identical contents do not create a version. Each v3 commit saves its snapshot in the same transaction as its receipt. Legacy writes log a warning if a snapshot cannot be recorded after the setting has already been saved. Back up the setting database and vault files together. When budgeting storage, include synced plugins and the size of each previous build.

## API

The history endpoints require access to the selected vault and `config_r`. Restoring also requires `config_w`.

- `GET /api/setting/histories?vault=...&path=...&page=1&pageSize=10` lists newest versions first without file bodies.
- `GET /api/setting/history?vault=...&id=...` returns the selected snapshot, a diff against its predecessor, and the live setting revision in `baseHash`.
- `GET /api/setting?vault=...&path=...` returns the current content and `revision`.
- `PUT /api/setting/history/restore` takes a JSON object with `vault`, `historyId`, `baseHash` and a fresh `clientOpId`. A concurrent edit returns conflict code 530. Fetch the current setting and review the changes before trying again.

History can be restored only to the matching live setting in its original vault. A restore does not recreate a deleted setting.
