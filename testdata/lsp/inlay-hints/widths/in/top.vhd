entity top is
  generic (DEPTH : natural := 8);
  port (
    level : in  integer range 0 to 1000;
    delta : in  integer range -5 to 4;
    full  : out bit
  );
end entity;

architecture rtl of top is
  constant LIMIT : natural := 900;
  signal count   : natural := 0;
  -- The range depends on a generic: no hint.
  signal fill    : natural range 0 to DEPTH;
begin
  count <= level + delta;
  fill  <= 0;
  full  <= '1' when count + fill > LIMIT else '0';
end architecture;
