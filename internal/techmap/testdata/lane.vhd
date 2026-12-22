library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

-- One lane of testdata/fpga/lanes: a shift register with feedback
-- feeds a multiplier, written as its additions, whose products are added
-- up. Every sum of a multiplication fits in the LUT beside its carry.
entity lane is
  generic (SEED : natural := 5);
  port (
    clk : in  std_logic;
    rst : in  std_logic;
    d   : in  std_logic;
    sum : out unsigned(19 downto 0));
end entity;

architecture rtl of lane is
  signal lfsr    : unsigned(15 downto 0) := to_unsigned(SEED, 16);
  signal product : unsigned(15 downto 0) := (others => '0');
  signal acc     : unsigned(19 downto 0) := (others => '0');

  function times(a, b : unsigned(7 downto 0)) return unsigned is
    variable p : unsigned(15 downto 0) := (others => '0');
  begin
    for i in b'range loop
      p := p(14 downto 0) & '0';
      if b(i) = '1' then
        p := p + a;
      end if;
    end loop;
    return p;
  end function;
begin
  step : process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        lfsr <= to_unsigned(SEED, 16);
      else
        lfsr <= lfsr(14 downto 0) &
          (lfsr(15) xor lfsr(13) xor lfsr(12) xor lfsr(10) xor d);
      end if;
    end if;
  end process;

  mac : process (clk)
  begin
    if rising_edge(clk) then
      product <= times(lfsr(7 downto 0), lfsr(15 downto 8));
      if rst = '1' then
        acc <= (others => '0');
      else
        acc <= acc + product;
      end if;
    end if;
  end process;

  sum <= acc;
end architecture;
