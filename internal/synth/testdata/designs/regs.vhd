-- The forms of registers and latches.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity regs is
  port (
    clk, clkb : in  std_logic;
    arst, srst, en, load : in std_logic;
    d         : in  std_logic_vector(7 downto 0);
    plain, sync, async, falling, enrst : out std_logic_vector(7 downto 0);
    aload     : out std_logic_vector(7 downto 0);
    part      : out std_logic_vector(7 downto 0);
    lat       : out std_logic_vector(3 downto 0);
    latrst    : out std_logic_vector(3 downto 0);
    vars      : out std_logic_vector(7 downto 0);
    vard      : out std_logic_vector(7 downto 0);
    cross     : out std_logic_vector(7 downto 0);
    cnt       : out natural range 0 to 9;
    bits      : out std_logic_vector(3 downto 0)
  );
end entity;

architecture rtl of regs is
  signal x : std_logic_vector(7 downto 0) := x"5a";
  signal c : natural range 0 to 9 := 3;
  signal b : std_logic_vector(3 downto 0);
begin
  plain <= d when rising_edge(clk);

  process (clk)
  begin
    if rising_edge(clk) then
      if srst = '1' then
        sync <= x"0f";
      elsif en = '1' then
        sync <= d;
      end if;
    end if;
  end process;

  process (clk, arst)
  begin
    if arst = '1' then
      async <= x"a5";
      part <= (others => '0');
      c <= 0;
    elsif rising_edge(clk) then
      if en = '1' then
        async <= d;
        part(3 downto 0) <= d(3 downto 0);
        if c = 9 then
          c <= 0;
        else
          c <= c + 1;
        end if;
      end if;
      part(7) <= d(7) xor part(7);
    end if;
  end process;
  cnt <= c;

  process (clk)
  begin
    if falling_edge(clk) and en = '1' then
      falling <= d;
    end if;
  end process;

  -- The reset is also gated by the enable.
  process (clk)
  begin
    if rising_edge(clk) then
      if en = '1' then
        if srst = '1' then
          enrst <= (others => '0');
        else
          enrst <= d;
        end if;
      end if;
    end if;
  end process;

  process (clk, load, d)
  begin
    if rising_edge(clk) then
      aload <= not d;
    end if;
    if load = '1' then
      aload <= d;
    end if;
  end process;

  process (en, d)
  begin
    if en = '1' then
      lat <= d(3 downto 0);
    end if;
  end process;

  process (all)
  begin
    if arst = '1' then
      latrst <= "0000";
    elsif load = '1' then
      latrst <= d(7 downto 4);
    end if;
  end process;

  process (clk)
    variable v, w : std_logic_vector(7 downto 0) := x"01";
  begin
    if rising_edge(clk) then
      vars <= v;         -- the old value: a register
      v := v(6 downto 0) & d(0);
      w := d xor v;      -- a wire
      vard <= w;
    end if;
  end process;

  process (clkb)
  begin
    if clkb'event and clkb = '1' then
      x <= d;
    end if;
  end process;
  cross <= x;

  g : for i in b'range generate
    process (clk) begin
      if rising_edge(clk) then
        b(i) <= d(i) xor d(i + 4);
      end if;
    end process;
  end generate;
  bits <= b;
end architecture;
