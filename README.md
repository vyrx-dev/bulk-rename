# bulk-rename

Rename many files at once: pairs from stdin, `$EDITOR`, or a filter command.
Every move is a real `mv(1)` call, ordered so nothing gets lost.

## Usage

    bulk-rename old new                     # plain mv
    <tool> | bulk-rename                    # src<TAB>dest pairs from stdin
    fzf -m | bulk-rename -e                 # rename in $EDITOR
    ls | bulk-rename -p sed 's/old/new/'    # rename through a command
    bulk-rename                             # editor on the current directory

Set `$BULK_RENAME_MV` to use a different mv binary.

## Install

    go install github.com/vyrx-dev/bulk-rename@latest
