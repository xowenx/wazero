///|
priv struct Book {
  used : FixedArray[Int32]
}

///|
let book : Book = { used: FixedArray::make(32, 0) }

///|
#export_name("reserve")
pub fn reserve(account : Int32, qty : Int32, limit : Int32) -> Int32 {
  if account < 0 || account >= book.used.length() || qty <= 0 || limit < 0 {
    return -2
  }
  let used = book.used[account]
  if used > limit || qty > limit - used {
    return -1
  }
  book.used[account] = used + qty
  book.used[account]
}

///|
#export_name("used")
pub fn used(account : Int32) -> Int32 {
  if account < 0 || account >= book.used.length() {
    return -2
  }
  book.used[account]
}

///|
#export_name("work")
pub fn work(n : Int32, seed : Int32) -> Int32 {
  let mut v = seed
  for _ in 0..<n {
    v = v * 1664525 + 1013904223
  }
  v
}
