package product

import "github.com/mbriggs/grail/job"

// Listing asks the worker to list a new product and tell its seller.
type Listing struct{ Product, Seller int64 }

const Listings job.Queue[Listing] = "listings"
