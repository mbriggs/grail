# Run with the local Ecto and Decimal beam directories on the code path.
defmodule Line do
  use Ecto.Schema

  schema "lines" do
    field(:units, :integer)
    belongs_to(:order, Order)
  end

  def changeset(row, params), do: Ecto.Changeset.cast(row, params, [:units])
end

defmodule Order do
  use Ecto.Schema

  schema "orders" do
    has_many(:lines, Line, on_replace: :delete)
  end
end

defmodule Probe do
  import Ecto.Changeset

  def run do
    casts =
      for raw <- [:missing, nil, "", " ", "0", "2", "bad", "4"] do
        params = if raw == :missing, do: %{}, else: %{"units" => raw}
        cs = cast({%{units: 2}, %{units: :integer}}, params, [:units])
        checked = validate_required(cs, [:units])
        {get_field(cs, :units), changed?(cs, :units), checked.valid?}
      end

    [
      {2, false, true},
      {nil, true, false},
      {nil, true, false},
      {nil, true, false},
      {0, true, true},
      {2, false, true},
      {2, false, false},
      {4, true, true}
    ] = casts

    # A struct default of nil cannot tell omission from an explicit nil by equality.
    fields =
      for params <- [%{}, %{"units" => nil}, %{"units" => 0}, %{"units" => " "}] do
        ordinary = cast(%Line{}, params, [:units])
        forced = cast(%Line{}, params, [:units], force_changes: true)
        {fetch_change(ordinary, :units), fetch_change(forced, :units)}
      end

    [{:error, :error}, {:error, {:ok, nil}}, {{:ok, 0}, {:ok, 0}}, {:error, {:ok, nil}}] = fields
    IO.inspect(fields, label: "Ecto changes with and without force_changes")

    order = %Order{id: 1, lines: [%Line{id: 1, units: 2}, %Line{id: 2, units: 3}]}

    nested =
      for params <- [%{}, %{"lines" => []}, %{"lines" => [%{"id" => "1", "units" => "4"}]}] do
        cs = order |> cast(params, []) |> cast_assoc(:lines)
        {:ok, result} = apply_action(cs, :update)
        Enum.map(result.lines, &{&1.id, &1.units})
      end

    [[{1, 2}, {2, 3}], [], [{1, 4}]] = nested

    identities =
      for ids <- [[1, 1], [3]] do
        attrs =
          Enum.with_index(ids, 5)
          |> Enum.map(fn {id, n} -> %{"id" => Integer.to_string(id), "units" => n} end)

        cs = order |> cast(%{"lines" => attrs}, []) |> cast_assoc(:lines)

        {cs.valid?,
         Enum.map(cs.changes.lines, fn line ->
           {line.action, line.data.id, get_field(line, :units)}
         end)}
      end

    [
      {true, [{:insert, nil, 6}, {:replace, 2, 3}, {:update, 1, 5}]},
      {true, [{:insert, nil, 5}, {:replace, 1, 2}, {:replace, 2, 3}]}
    ] = Enum.map(identities, fn {valid, actions} -> {valid, Enum.sort(actions)} end)

    attrs = [%{"id" => "1", "units" => 5}, %{"units" => 7}, %{"units" => 7}]
    mixed = order |> cast(%{"lines" => attrs}, []) |> cast_assoc(:lines)
    {:ok, updated} = apply_action(mixed, :update)
    [{1, 5}, {nil, 7}, {nil, 7}] = Enum.map(updated.lines, &{&1.id, &1.units})

    IO.inspect(identities, label: "Ecto identity actions")
    IO.inspect({casts, nested}, label: "Ecto")
  end
end

Probe.run()
