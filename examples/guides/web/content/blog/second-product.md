# The second product broke the tutorial

A one-product form worked. Importing two products exposed a decision the scaffold had made on the shop owner's behalf.

## A cup and a blank {#cup}

The shop in [Getting started](/guides/getting-started) sells mugs. A buyer wants to add a whole shipment at once. The first product is a cup. The second line has a price and a quantity, but the supplier left its name blank.

The buyer wants to correct the file and try again. If the cup made it into the catalog on the first attempt, the retry could leave two cups on the shelf.

We already had a method for saving a product. It checked the name and wrote the row. The obvious next step was to open a transaction around the import and pass it down to that method.

The PostgreSQL shop accepted the change. The SQLite shop failed to compile.

## Who gets to commit? {#commit}

The SQLite scaffold asked for a pool, `*sql.DB`. The buyer's import had a transaction, `*sqlite.Tx`. Passing the pool just to satisfy the compiler would put the save outside the import. With a single connection it could also leave the save waiting for the connection the importer already held.

The generated records already accepted either handle through `sqlite.DB`. Changing the scaffold to take the same argument let us keep the form's validation and the buyer's transaction. The single-product form still passes its pool. The importer passes its transaction. Neither caller needs a new method.

## The test we kept {#test}

The [import exercise](/guides/transactions#import) checks two things after the blank name. The catalog must be empty, and the progress counter must still read zero. Then it imports a cup and a plate together. Both should appear in the count only after commit.

The generator's own test takes a different route. It creates a product, edits it in the same transaction and cancels the whole operation. That catches a regression that a test of the form alone would miss.

This is why we run the code readers see. The first example showed that the scaffold worked. The second asked whether you could keep using it.
