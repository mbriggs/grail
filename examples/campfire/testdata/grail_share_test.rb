require "system/sharing_files_test"

class SharingFilesTest
  test "share keeps its bounds during a slow download" do
    with_share_sheet do
      join_room rooms(:designers)
      open_lightbox @moon
      button = share_button
      bounds = -> { button.evaluate_script("this.getBoundingClientRect().toJSON()") }
      original = bounds.call
      page.execute_script <<~JS
        const fetchFile = window.fetch
        window.fetch = async (...args) => {
          window.fetch = fetchFile
          await new Promise(resolve => window.startDownload = resolve)
          return fetchFile(...args)
        }
      JS
      button.click
      assert_selector ".lightbox__btn--share[aria-busy=true]"
      assert_equal original, bounds.call
      page.execute_script("window.startDownload()")
      assert_shared [ "moon.jpg" ]
    end
  end
end
