# Mixthree

App macOS en Go qui analyse une bibliothèque musicale, trie les titres pour les enchaîner, puis joue le set sur 2 ou 4 decks.

- **Analyse** : tempo, premier temps, tonalité, énergie, passages chantés (classificateur audio de macOS, sur la machine). Des paroles synchronisées (`.lrc` à côté du fichier, tags, ou lrclib.net si l'option est cochée) affinent le repérage des voix.
- **Tri** : tempo, roue Camelot, énergie.
- **Transitions** : points de sortie et d'entrée, durée, boucles, échange des basses, boucle d'un troisième deck quand trois titres s'accordent. Tout se modifie à la main.
- **Refrains** : repérés par les passages forts qui reviennent et par les paroles répétées. Quand tempo et tonalité s'accordent, la transition va de refrain à refrain sans attendre la fin.
- **Effets** : filtre, écho, réverbe, flanger et phaser par deck, calés sur le tempo.
- **Contrôle** : pendant le set, chaque transition à venir est jouée en silence. Un décalage est corrigé, et deux titres dont les temps glissent s'enchaînent sans se superposer. « Écouter les transitions » ne joue que les passages.

## Compiler

Il faut Go et les outils Xcode, sur macOS 13 ou plus récent.

```sh
make build   # build/bin/Mixthree.app
make test
```

`make test` tourne sur des sons synthétiques. Pour essayer sur de vrais fichiers :
`MIXTHREE_FILE=/chemin/titre.m4a go test -run RealFile -v`

La bibliothèque est enregistrée dans `~/Library/Application Support/Mixthree`. Les fichiers audio ne sont jamais modifiés.

## Où est quoi

| Fichier | Rôle |
| --- | --- |
| `analyze.go`, `vocals_darwin.*` | mesure d'un titre |
| `planner.go` | ordre et choix des transitions |
| `check.go` | contrôle du calage sur le son réel |
| `deck.go`, `engine.go` | lecture, time-stretch, boucles, égaliseur, mixage automatique |
| `fx.go` | effets |
| `library.go` | import, tags, paroles, sauvegarde |
| `app.go`, `frontend/` | interface |
