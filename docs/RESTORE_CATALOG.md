# Restoring the catalog from your backup drive

The catalog, `~/Photos/catalog.db`, is Framelog's list of every photo it has
imported and every card it has checked. After each backup, Framelog saves a
dated copy in the `catalog` folder on your backup drive, next to `originals`:

```
catalog-20261221T140311Z.db      ← saved 21 December 2026, 14:03:11 UTC
```

It keeps the newest 10, plus any older one that lists more photos than the
newest does. If nothing changed since the last copy, it doesn't save another.

If your Mac died, or the catalog was lost or damaged:

1. **On a new Mac, bring the photos back first.** Use the same macOS account
   name as before, because the catalog remembers where each photo is
   (`/Users/<name>/Photos/originals/…`). Install Framelog, then copy the
   `originals` folder from the backup drive into `~/Photos/`.
2. **Stop Framelog.** Choose **Settings → Quit**, then stop the background
   daemon too; quitting the app doesn't do that. In Terminal:

   ```bash
   /Applications/Framelog.app/Contents/MacOS/framelogd uninstall
   pgrep framelogd
   ```

   This doesn't touch your photos. The second line must print nothing; if it
   prints a number, wait a few seconds and run it again. Don't go on while
   Framelog is running.
3. **Move the old catalog out of the way,** together with `catalog.db-wal` and
   `catalog.db-shm` if they are there. Those two hold unfinished changes for
   the *old* catalog. Left beside a restored one, they can damage it.

   ```bash
   mkdir -p ~/Photos/old-catalog
   mv ~/Photos/catalog.db* ~/Photos/old-catalog/
   ```

   "No matches found" just means there was no old catalog.
4. **Copy the snapshot back** under the name `catalog.db`. Usually you want the
   newest one. If the catalog had been emptied or damaged, pick one from before
   that happened; a sudden drop in file size is a good clue.

   ```bash
   cp "/Volumes/<your drive>/catalog/catalog-20261221T140311Z.db" ~/Photos/catalog.db
   ```
5. **Start Framelog.** Open the app and click **Install core**. Check that the
   number of photos looks right, then delete `~/Photos/old-catalog`.

Photos imported after the snapshot was saved are still in `originals/`, but the
restored catalog doesn't list them. If their card isn't formatted yet, insert it
again: Framelog imports them again under the same file names and lists them.

