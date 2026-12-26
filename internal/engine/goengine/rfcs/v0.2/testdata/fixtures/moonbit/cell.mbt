///|
priv struct Cell {
  mut value : Int32
}

///|
let cell : Cell = { value: 0 }

///|
#export_name("swap")
pub fn swap(next : Int32) -> Int32 {
  let old = cell.value
  cell.value = next
  old
}

///|
#export_name("read")
pub fn read() -> Int32 {
  cell.value
}
