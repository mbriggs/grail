// Register every *_controller.js file in this folder. For example,
// line_item_controller.js handles data-controller="line-item".
import {eagerLoadControllersFrom} from "@hotwired/stimulus-loading"
import {application} from "controllers/application"

eagerLoadControllersFrom("controllers", application)
